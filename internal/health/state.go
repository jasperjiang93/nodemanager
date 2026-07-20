package health

import (
	"time"

	"nodemanager/internal/model"
)

// This file is the alerting state machine. Everything here is a pure function:
// it never touches the database and never sends an alert, it only computes.

type regionStat struct {
	Total             int
	Unhealthy         int
	AffectedCustomers int
}

// decideNode computes a node's new state from a single probe result.
// Every node produces an update every round -- including the ones whose status
// did not change -- so that last_check_time stays accurate for healthy nodes too.
func decideNode(node model.Node, probeSucceeded bool, now time.Time, failureThreshold int) model.NodeHealthUpdate {
	update := model.NodeHealthUpdate{
		IPAddress:       node.IPAddress,
		OldStatus:       node.Status,
		LastCheckTime:   now,
		LastSuccessTime: node.LastSuccessTime,
	}

	if probeSucceeded {
		update.Status = model.StatusHealthy
		update.Count = 0
		update.LastSuccessTime = &now
	} else {
		update.Count = node.ConsecutiveFailureCount + 1
		update.Status = node.Status
		if update.Count >= failureThreshold {
			update.Status = model.StatusUnhealthy
		}
	}

	return update
}

// nodeTransition reports whether a write crosses the alert or recovery boundary.
func nodeTransition(update model.NodeHealthUpdate) (down, recovered bool) {
	down = update.Status == model.StatusUnhealthy && update.OldStatus != model.StatusUnhealthy
	recovered = update.Status == model.StatusHealthy && update.OldStatus == model.StatusUnhealthy
	return down, recovered
}

// regionTally accumulates one region's counts while walking the node list.
// Customers are collected in a set because one customer may own many nodes in the
// same region, and the alert rule counts distinct customers.
type regionTally struct {
	total     int
	unhealthy int
	customers map[string]struct{}
}

// aggregateRegions counts unhealthy nodes and affected customers per region.
// The statuses come from the updates just computed this round; region and
// customer membership comes from the nodes snapshot.
func aggregateRegions(nodes []model.Node, updates []model.NodeHealthUpdate) map[string]regionStat {
	probedStatusByIP := make(map[string]string, len(updates))
	for _, update := range updates {
		probedStatusByIP[update.IPAddress] = update.Status
	}

	talliesByRegion := make(map[string]*regionTally)

	for _, node := range nodes {
		tally := talliesByRegion[node.RegionID]
		if tally == nil {
			tally = &regionTally{customers: make(map[string]struct{})}
			talliesByRegion[node.RegionID] = tally
		}

		// A node whose probe panicked has no result this round -- fall back to
		// the status from the snapshot.
		status := node.Status
		if probedStatus, wasProbed := probedStatusByIP[node.IPAddress]; wasProbed {
			status = probedStatus
		}

		tally.total++
		if status == model.StatusUnhealthy {
			tally.unhealthy++
			tally.customers[node.CustomerID] = struct{}{}
		}
	}

	stats := make(map[string]regionStat, len(talliesByRegion))
	for regionID, tally := range talliesByRegion {
		stats[regionID] = regionStat{
			Total:             tally.total,
			Unhealthy:         tally.unhealthy,
			AffectedCustomers: len(tally.customers),
		}
	}
	return stats
}

type regionDownEvent struct {
	RegionID          string
	Unhealthy         int
	Total             int
	AffectedCustomers int
}

// regionOutcome is everything one round of region evaluation produces:
// what to write, what to delete, and what events to emit.
type regionOutcome struct {
	Upserts   []model.RegionAlert
	Deletes   []string
	Down      []regionDownEvent
	Recovered []string
}

// isBreaching reports whether a region currently meets both outage conditions.
// Both bounds are strict, so a region sitting exactly on either one does not count.
func isBreaching(stat regionStat, unhealthyThresholdPercent, minCustomers int) bool {
	// Total is at least 1: a region only appears in stats if a node was counted into it.
	unhealthyPercent := float64(stat.Unhealthy) / float64(stat.Total) * 100
	return unhealthyPercent > float64(unhealthyThresholdPercent) &&
		stat.AffectedCustomers > minCustomers
}

// decideRegions evaluates each region. More than unhealthyThresholdPercent% of
// its nodes unhealthy AND more than minCustomers customers affected counts as
// "the condition holds" -- both bounds are strict. It must hold for
// breachThreshold consecutive rounds before an alert fires. Once the condition
// lifts the counter is cleared, and a recovery event is emitted only if an alert
// had actually been sent.
func decideRegions(
	stats map[string]regionStat,
	existing []model.RegionAlert,
	unhealthyThresholdPercent, minCustomers, breachThreshold int,
) regionOutcome {
	storedByRegion := make(map[string]model.RegionAlert, len(existing))
	for _, alert := range existing {
		storedByRegion[alert.RegionID] = alert
	}

	var outcome regionOutcome
	for regionID, stat := range stats {
		breaching := isBreaching(stat, unhealthyThresholdPercent, minCustomers)
		stored, hasStored := storedByRegion[regionID]

		switch {
		// Healthy now and no streak on record: nothing to write, nothing to say.
		case !breaching && !hasStored:

		// The streak just ended. Dropping the row is what resets the counter, and
		// a recovery is only news if we had actually alerted.
		case !breaching && hasStored:
			outcome.Deletes = append(outcome.Deletes, regionID)
			if stored.Alerted {
				outcome.Recovered = append(outcome.Recovered, regionID)
			}

		// Still breaching: extend the streak, and alert the first time it is long enough.
		default:
			consecutiveRounds := 1
			if hasStored {
				consecutiveRounds = stored.ConsecutiveFailureCount + 1
			}
			wasAlerted := hasStored && stored.Alerted
			nowAlerted := wasAlerted || consecutiveRounds >= breachThreshold

			outcome.Upserts = append(outcome.Upserts, model.RegionAlert{
				RegionID:                regionID,
				ConsecutiveFailureCount: consecutiveRounds,
				Alerted:                 nowAlerted,
			})
			if !wasAlerted && nowAlerted {
				outcome.Down = append(outcome.Down, regionDownEvent{
					RegionID:          regionID,
					Unhealthy:         stat.Unhealthy,
					Total:             stat.Total,
					AffectedCustomers: stat.AffectedCustomers,
				})
			}
		}
	}

	// A stored row whose region has no nodes left at all: every node was deleted
	// while the alert was open. Clean up silently -- nobody is waiting on it.
	for regionID := range storedByRegion {
		if _, regionStillHasNodes := stats[regionID]; !regionStillHasNodes {
			outcome.Deletes = append(outcome.Deletes, regionID)
		}
	}
	return outcome
}
