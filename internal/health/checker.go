package health

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"nodemanager/internal/config"
	"nodemanager/internal/model"
	"nodemanager/internal/repository"
)

// writeTimeout caps the persistence phase of a round. It is independent of the
// round cadence: the probe results are already in hand and must be written, or
// this round's counters are lost.
const writeTimeout = 5 * time.Second

type Checker struct {
	repo    *repository.NodeRepository
	prober  Prober
	alerter Alerter

	interval         time.Duration
	checkTimeout     time.Duration
	maxConcurrency   int
	failureThreshold int

	regionUnhealthyPercent int
	regionMinCustomers     int
	regionFailureThreshold int

	// lastRound is when the most recent round completed successfully (UnixNano);
	// the watchdog uses it to tell whether the check loop has stalled.
	lastRound atomic.Int64
}

func NewChecker(repo *repository.NodeRepository, prober Prober, alerter Alerter, cfg config.AlertingConfig) *Checker {
	return &Checker{
		repo:             repo,
		prober:           prober,
		alerter:          alerter,
		interval:         time.Duration(cfg.HealthCheckInterval) * time.Second,
		checkTimeout:     time.Duration(cfg.CheckTimeout) * time.Second,
		maxConcurrency:   cfg.MaxConcurrency,
		failureThreshold: cfg.FailureThreshold,

		regionUnhealthyPercent: cfg.RegionDownThreshold,
		regionMinCustomers:     cfg.RegionMinCustomers,
		regionFailureThreshold: cfg.RegionFailureThreshold,
	}
}

// Run executes health checks periodically until ctx is cancelled. The next round
// starts after the previous one finishes, so rounds never overlap.
func (c *Checker) Run(ctx context.Context) {
	log.Printf("health checker started: interval=%s timeout=%s concurrency=%d threshold=%d",
		c.interval, c.checkTimeout, c.maxConcurrency, c.failureThreshold)
	c.lastRound.Store(time.Now().UnixNano()) // startup grace, so the first round is not flagged before it finishes
	go c.watchdog(ctx)

	for {
		err := c.runRound(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("health check round failed: %v", err)
		}
		if err == nil {
			// Only successful rounds count as a heartbeat: if the DB keeps failing
			// the heartbeat goes stale and the watchdog alerts.
			c.lastRound.Store(time.Now().UnixNano())
		}

		// interval is the wait *after* a full round completes. Rounds have no
		// deadline and are never truncated, so every node is checked every round;
		// round duration is naturally capped by the per-probe timeout
		// (at most ~ceil(nodes/concurrency) x check_timeout).
		select {
		case <-ctx.Done():
			log.Println("health checker stopped")
			return
		case <-time.After(c.interval):
		}
	}
}

// runRound executes one full round: read snapshot -> probe concurrently ->
// persist and alert -> aggregate by region.
func (c *Checker) runRound(ctx context.Context) error {
	nodes, err := c.repo.ListAll(ctx)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		return nil
	}

	updates := c.probeAll(ctx, nodes)
	if ctx.Err() != nil {
		// Shutting down: many probes were cancelled midway, so this round's
		// results are incomplete and must not be written.
		return ctx.Err()
	}

	// The write phase hangs off the root ctx: the results are in hand, they have to land.
	writeCtx, cancelWrite := context.WithTimeout(ctx, writeTimeout)
	defer cancelWrite()

	if err := c.repo.UpdateNodeHealth(writeCtx, updates); err != nil {
		return fmt.Errorf("persist %d node updates: %w", len(updates), err)
	}

	alerts, recoveries := c.alertNodes(updates)
	if err := c.evaluateRegions(writeCtx, nodes, updates); err != nil {
		return err
	}

	log.Printf("health round: nodes=%d written=%d alerts=%d recoveries=%d",
		len(nodes), len(updates), alerts, recoveries)
	return nil
}

// probeAll probes every node concurrently and returns their new states.
// Concurrency is bounded by max_concurrency and each probe by check_timeout, so a
// round takes at most ceil(nodes/concurrency) x check_timeout.
func (c *Checker) probeAll(ctx context.Context, nodes []model.Node) []model.NodeHealthUpdate {
	var mu sync.Mutex
	updates := make([]model.NodeHealthUpdate, 0, len(nodes))

	probeGroup := &errgroup.Group{}
	probeGroup.SetLimit(c.maxConcurrency)
	for _, node := range nodes {
		probeGroup.Go(func() error {
			// errgroup does not recover panics, it would let one kill the whole
			// process. Catching it here narrows the blast radius to "this node has
			// no result this round" -- the prober will eventually be a real HTTP
			// or third-party SDK call, which is where panics realistically come from.
			defer func() {
				if panicValue := recover(); panicValue != nil {
					log.Printf("probe panicked for node %s: %v", node.IPAddress, panicValue)
				}
			}()

			checkCtx, cancel := context.WithTimeout(ctx, c.checkTimeout)
			ok := c.prober.Probe(checkCtx, node.IPAddress, node.RegionID)
			cancel()

			if !ok && ctx.Err() != nil {
				return nil // the failure came from shutdown cancellation, not a dead node
			}
			update := decideNode(node, ok, time.Now(), c.failureThreshold)

			mu.Lock()
			defer mu.Unlock() // defer so a panic still unlocks, otherwise every other goroutine deadlocks
			updates = append(updates, update)
			return nil
		})
	}
	// Every branch returns nil today; this guards against a future `return err`
	// being swallowed silently.
	if err := probeGroup.Wait(); err != nil {
		log.Printf("probe phase had goroutine errors: %v", err)
	}
	return updates
}

// alertNodes emits down/recovery events for nodes that changed state this round.
func (c *Checker) alertNodes(updates []model.NodeHealthUpdate) (alerts, recoveries int) {
	for _, update := range updates {
		switch down, recovered := nodeTransition(update); {
		case down:
			c.alerter.NodeDown(update.IPAddress)
			alerts++
		case recovered:
			c.alerter.NodeRecovered(update.IPAddress)
			recoveries++
		}
	}
	return alerts, recoveries
}

// evaluateRegions reads the current alert state, does the aggregation and the
// decision in Go, then writes the result back.
func (c *Checker) evaluateRegions(ctx context.Context, nodes []model.Node, updates []model.NodeHealthUpdate) error {
	existing, err := c.repo.ListRegionAlerts(ctx)
	if err != nil {
		return err
	}

	stats := aggregateRegions(nodes, updates)
	outcome := decideRegions(stats, existing, c.regionUnhealthyPercent, c.regionMinCustomers, c.regionFailureThreshold)

	if err := c.repo.UpsertRegionAlerts(ctx, outcome.Upserts); err != nil {
		return err
	}
	if err := c.repo.DeleteRegionAlerts(ctx, outcome.Deletes); err != nil {
		return err
	}

	for _, event := range outcome.Down {
		c.alerter.RegionDown(event.RegionID, event.Unhealthy, event.Total, event.AffectedCustomers)
	}
	for _, regionID := range outcome.Recovered {
		c.alerter.RegionRecovered(regionID)
	}
	return nil
}
