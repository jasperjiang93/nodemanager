package health

import (
	"log"
	"time"
)

// Alerter emits alert and recovery events. Every event is decided once, and only
// when a threshold is actually crossed, so it does not deduplicate.
//
// It writes to the log today. Wiring up PagerDuty or Slack means changing these
// method bodies -- there is deliberately no interface here, since there is only
// one way to deliver an alert.
type Alerter struct{}

func (Alerter) NodeDown(ip string) {
	log.Printf("[ALERT] node %s is unhealthy", ip)
}

func (Alerter) NodeRecovered(ip string) {
	log.Printf("[RECOVERY] node %s is healthy again", ip)
}

// CheckerStalled and CheckerResumed are fired by the watchdog when the check loop
// itself stalls or comes back.
func (Alerter) CheckerStalled(lastRound time.Time) {
	log.Printf("[ALERT] health checker stalled: no completed round since %s", lastRound.Format(time.RFC3339))
}

func (Alerter) CheckerResumed() {
	log.Printf("[RECOVERY] health checker resumed")
}

// RegionDown and RegionRecovered are the region-level aggregate alerts.
func (Alerter) RegionDown(regionID string, unhealthy, total, affectedCustomers int) {
	log.Printf("[ALERT] region %s down: %d/%d nodes unhealthy across %d customers",
		regionID, unhealthy, total, affectedCustomers)
}

func (Alerter) RegionRecovered(regionID string) {
	log.Printf("[RECOVERY] region %s recovered", regionID)
}
