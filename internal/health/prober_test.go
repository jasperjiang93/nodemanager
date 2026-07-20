package health

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The whole point of the simulated prober is that failures are correlated by
// region: a region in outage fails nearly everything, a healthy one nearly
// nothing. Independent failures would never produce a region-wide outage.
func TestSimulatedProberCorrelatesByRegion(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name          string
		outageRate    float64
		wantFailedMin int
		wantFailedMax int
	}{
		{name: "every region in outage: nearly all probes fail", outageRate: 1, wantFailedMin: 85, wantFailedMax: 100},
		{name: "no region in outage: nearly all probes succeed", outageRate: 0, wantFailedMin: 0, wantFailedMax: 15},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			prober := &SimulatedProber{
				BaseFailureRate:   0.05,
				OutageFailureRate: 0.95,
				OutageRate:        testCase.outageRate,
				PhaseDuration:     time.Hour,
			}

			// Probed concurrently: each probe sleeps 5-25ms, so serially this would
			// take seconds. It also matches how probeAll really calls the prober.
			const probes = 100
			var failed atomic.Int64
			var wg sync.WaitGroup
			for i := 0; i < probes; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if !prober.Probe(ctx, "10.0.0.1", "region-001") {
						failed.Add(1)
					}
				}()
			}
			wg.Wait()

			if got := int(failed.Load()); got < testCase.wantFailedMin || got > testCase.wantFailedMax {
				t.Errorf("%d/%d probes failed, want between %d and %d",
					got, probes, testCase.wantFailedMin, testCase.wantFailedMax)
			}
		})
	}
}

// A hanging probe must block until the caller's context gives up, rather than
// returning quickly. This is the path check_timeout exists for, and the reason a
// probe occupies a concurrency slot for the full timeout.
func TestSimulatedProberHangsUntilTimeout(t *testing.T) {
	prober := &SimulatedProber{
		BaseFailureRate: 1, // always fail
		OutageRate:      0,
		HangRate:        1, // and every failure hangs
		PhaseDuration:   time.Hour,
	}

	const timeout = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	if prober.Probe(ctx, "10.0.0.1", "region-001") {
		t.Fatal("a probe that hung past the timeout must report failure")
	}
	// The probe must have been ended by the context, not by its own 5-25ms timer.
	if elapsed := time.Since(start); elapsed < timeout-10*time.Millisecond {
		t.Errorf("probe returned after %v, expected it to hang for ~%v", elapsed, timeout)
	}
}

// The complement: with HangRate 0 a failure comes back immediately, so the
// timeout is never involved.
func TestSimulatedProberFailsFastWhenNotHanging(t *testing.T) {
	prober := &SimulatedProber{
		BaseFailureRate: 1, // always fail
		OutageRate:      0,
		HangRate:        0, // but never hang
		PhaseDuration:   time.Hour,
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	if prober.Probe(ctx, "10.0.0.1", "region-001") {
		t.Fatal("expected a failure")
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("a fast failure took %v, expected it well under the 1s timeout", elapsed)
	}
}

// A successful probe must never hang, whatever HangRate says.
func TestSimulatedProberSuccessNeverHangs(t *testing.T) {
	prober := &SimulatedProber{
		BaseFailureRate: 0, // always succeed
		OutageRate:      0,
		HangRate:        1,
		PhaseDuration:   time.Hour,
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if !prober.Probe(ctx, "10.0.0.1", "region-001") {
		t.Error("a successful probe must not be turned into a hang")
	}
}

// A region's phase must be sticky for PhaseDuration, otherwise every probe would
// re-roll independently and the correlation would be lost.
func TestSimulatedProberPhaseIsSticky(t *testing.T) {
	prober := &SimulatedProber{
		BaseFailureRate:   0,
		OutageFailureRate: 1,
		OutageRate:        0.5,
		PhaseDuration:     time.Hour,
	}

	first := prober.failureRate("region-001")
	for i := 0; i < 50; i++ {
		if got := prober.failureRate("region-001"); got != first {
			t.Fatalf("phase flipped mid-window: got %v, first roll was %v", got, first)
		}
	}
}

// An expired phase gets re-rolled rather than staying pinned forever.
func TestSimulatedProberPhaseExpires(t *testing.T) {
	prober := &SimulatedProber{
		BaseFailureRate:   0,
		OutageFailureRate: 1,
		OutageRate:        1, // always re-roll into an outage, so the result is deterministic
		PhaseDuration:     -time.Second,
	}

	// A negative duration means the phase is already expired when written, so the
	// next call must re-roll instead of reusing it.
	prober.failureRate("region-001")
	if got := prober.failureRate("region-001"); got != 1 {
		t.Errorf("failure rate after re-roll = %v, want 1", got)
	}
	if len(prober.regions) != 1 {
		t.Errorf("expected the region to stay tracked, got %d entries", len(prober.regions))
	}
}
