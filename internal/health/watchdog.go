package health

// Monitors the monitor itself: if the check loop wedges or exits silently, no node
// will ever be alerted on and the system is blind without saying so. The watchdog
// catches that via a heartbeat timestamp.

import (
	"context"
	"time"
)

// stallThreshold is how many intervals the heartbeat may go stale before the loop
// is declared stalled. Note that round duration grows with the number of nodes, so
// this multiplier needs to grow too as the fleet scales -- otherwise a healthy but
// slow round gets misreported as a stall.
const stallThreshold = 2

// watchdog checks the heartbeat once per interval: if no round has completed
// successfully for stallThreshold intervals (wedged loop, silent exit, sustained
// DB failure) it alerts, and emits a recovery event once rounds resume.
// It only covers "the loop stalled" -- if the whole process dies the watchdog dies
// with it, and external monitoring has to catch that.
func (c *Checker) watchdog(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	stalled := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, c.lastRound.Load())
			switch {
			case time.Since(last) > stallThreshold*c.interval && !stalled:
				c.alerter.CheckerStalled(last)
				stalled = true
			case time.Since(last) <= stallThreshold*c.interval && stalled:
				c.alerter.CheckerResumed()
				stalled = false
			}
		}
	}
}
