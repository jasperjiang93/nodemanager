package health

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// Prober checks whether a single node is alive. A timeout and a failed probe both
// return false. The real implementation (HTTP/TCP ping to that IP) plugs in here.
// regionID is passed so simulations can correlate failures by region; a real
// prober only needs the IP.
type Prober interface {
	Probe(ctx context.Context, ip, regionID string) bool
}

// SimulatedProber fakes a network probe: 5-25ms of random latency, then a
// coin flip weighted by the node's region.
//
// Failures are deliberately *correlated by region* rather than independent. With
// an i.i.d. failure rate, a region-wide outage essentially never happens -- the
// odds of enough nodes in the same region failing enough rounds in a row are
// vanishing -- so the region alerting path would never be exercised. Real
// datacenter failures are the opposite: a rack, a switch, or an uplink goes and
// takes dozens of unrelated customers' nodes with it, all at once.
//
// So each region is independently placed in one of two phases:
//
//	healthy: nodes fail at BaseFailureRate    (background noise)
//	outage:  nodes fail at OutageFailureRate  (the thing we want to alert on)
//
// A region's phase is re-rolled every PhaseDuration, entering an outage with
// probability OutageRate. That produces outages that start, trip the alert, then
// end -- so both the alert and the recovery path get exercised.
//
// A fraction HangRate of failures manifest as a hang rather than a fast refusal.
// That distinction matters: a machine that is truly down usually black-holes
// packets, so the probe blocks until check_timeout cancels it. Only a host that
// is up with a closed port refuses quickly. Without hangs the timeout path is
// dead code and probes never hold a concurrency slot, so neither check_timeout
// nor max_concurrency does anything observable.
type SimulatedProber struct {
	BaseFailureRate   float64
	OutageFailureRate float64
	OutageRate        float64
	HangRate          float64
	PhaseDuration     time.Duration

	mu      sync.Mutex
	regions map[string]regionPhase
}

// hangDelay stands in for "never answers". It only needs to outlast any sane
// check_timeout; the caller's context is what actually ends the probe.
const hangDelay = time.Hour

type regionPhase struct {
	outage bool
	until  time.Time
}

func (p *SimulatedProber) Probe(ctx context.Context, _, regionID string) bool {
	// Decide the outcome first: whether this probe fails determines whether it is
	// allowed to hang, so the coin flip has to happen before the delay.
	failed := rand.Float64() < p.failureRate(regionID)

	delay := time.Duration(5+rand.IntN(20)) * time.Millisecond
	if failed && rand.Float64() < p.HangRate {
		delay = hangDelay
	}

	select {
	case <-ctx.Done():
		return false // timed out, or shutting down -- either way, not a success
	case <-time.After(delay):
	}
	return !failed
}

// failureRate returns the current failure rate for a region, re-rolling its phase
// if the previous one has expired. Probes run concurrently, hence the mutex; it is
// held only for map bookkeeping, never across the probe delay.
func (p *SimulatedProber) failureRate(regionID string) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.regions == nil {
		p.regions = make(map[string]regionPhase)
	}

	now := time.Now()
	phase, tracked := p.regions[regionID]
	if !tracked || now.After(phase.until) {
		phase = regionPhase{
			outage: rand.Float64() < p.OutageRate,
			until:  now.Add(p.PhaseDuration),
		}
		p.regions[regionID] = phase
	}

	if phase.outage {
		return p.OutageFailureRate
	}
	return p.BaseFailureRate
}
