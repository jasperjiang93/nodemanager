package health

import (
	"testing"
	"time"

	"nodemanager/internal/model"
)

// Node alert state machine: Fail Fail Fail -> Alert, further failures stay silent,
// Success -> Recovery, and a later outage can alert again.
func TestNodeAlertSequence(t *testing.T) {
	const threshold = 3
	now := time.Now()

	steps := []struct {
		name           string
		probeSucceeded bool
		wantDown       bool
		wantRecovered  bool
	}{
		{name: "fail 1", probeSucceeded: false},
		{name: "fail 2", probeSucceeded: false},
		{name: "fail 3 fires the alert", probeSucceeded: false, wantDown: true},
		{name: "fail 4 does not re-alert", probeSucceeded: false},
		{name: "fail 5 does not re-alert", probeSucceeded: false},
		{name: "recovers", probeSucceeded: true, wantRecovered: true},
		{name: "second outage, fail 1", probeSucceeded: false},
		{name: "second outage, fail 2", probeSucceeded: false},
		{name: "second outage, fail 3 alerts again", probeSucceeded: false, wantDown: true},
	}

	node := model.Node{IPAddress: "10.0.0.1", Status: model.StatusHealthy}
	for _, step := range steps {
		update := decideNode(node, step.probeSucceeded, now, threshold)
		down, recovered := nodeTransition(update)
		if down != step.wantDown || recovered != step.wantRecovered {
			t.Errorf("%s: down=%v recovered=%v, want down=%v recovered=%v",
				step.name, down, recovered, step.wantDown, step.wantRecovered)
		}
		node.Status, node.ConsecutiveFailureCount = update.Status, update.Count
		node.LastSuccessTime = update.LastSuccessTime
	}
}

func TestDecideNode(t *testing.T) {
	now := time.Now()
	const ip = "10.0.0.1"

	tests := []struct {
		name           string
		state          model.Node
		probeSucceeded bool
		wantStatus     string
		wantCount      int
	}{
		{
			name:           "healthy node probes fine: status and counter both unchanged",
			state:          model.Node{IPAddress: ip, Status: model.StatusHealthy},
			probeSucceeded: true, wantStatus: model.StatusHealthy, wantCount: 0,
		},
		{
			name:           "first failure: counter 1, still healthy below threshold",
			state:          model.Node{IPAddress: ip, Status: model.StatusHealthy},
			probeSucceeded: false, wantStatus: model.StatusHealthy, wantCount: 1,
		},
		{
			name:           "threshold reached: flips to unhealthy",
			state:          model.Node{IPAddress: ip, Status: model.StatusHealthy, ConsecutiveFailureCount: 2},
			probeSucceeded: false, wantStatus: model.StatusUnhealthy, wantCount: 3,
		},
		{
			name:           "unhealthy node keeps failing: counter grows, status unchanged",
			state:          model.Node{IPAddress: ip, Status: model.StatusUnhealthy, ConsecutiveFailureCount: 7},
			probeSucceeded: false, wantStatus: model.StatusUnhealthy, wantCount: 8,
		},
		{
			name:           "unhealthy node recovers: a single success resets it",
			state:          model.Node{IPAddress: ip, Status: model.StatusUnhealthy, ConsecutiveFailureCount: 9},
			probeSucceeded: true, wantStatus: model.StatusHealthy, wantCount: 0,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			update := decideNode(testCase.state, testCase.probeSucceeded, now, 3)
			if update.Status != testCase.wantStatus || update.Count != testCase.wantCount {
				t.Errorf("status=%s count=%d, want status=%s count=%d",
					update.Status, update.Count, testCase.wantStatus, testCase.wantCount)
			}
			if testCase.probeSucceeded && (update.LastSuccessTime == nil || !update.LastSuccessTime.Equal(now)) {
				t.Errorf("a successful probe should update last_success_time")
			}
		})
	}
}

func TestAggregateRegions(t *testing.T) {
	nodes := []model.Node{
		{IPAddress: "10.0.0.1", RegionID: "us-east-1", CustomerID: "a", Status: model.StatusHealthy},
		{IPAddress: "10.0.0.2", RegionID: "us-east-1", CustomerID: "a", Status: model.StatusHealthy}, // same customer's second box
		{IPAddress: "10.0.0.3", RegionID: "us-east-1", CustomerID: "b", Status: model.StatusHealthy},
		{IPAddress: "10.0.0.4", RegionID: "us-central1", CustomerID: "a", Status: model.StatusHealthy},
	}
	updates := []model.NodeHealthUpdate{
		{IPAddress: "10.0.0.1", Status: model.StatusUnhealthy},
		{IPAddress: "10.0.0.2", Status: model.StatusUnhealthy},
		{IPAddress: "10.0.0.3", Status: model.StatusUnhealthy},
		{IPAddress: "10.0.0.4", Status: model.StatusHealthy},
	}

	stats := aggregateRegions(nodes, updates)

	east := stats["us-east-1"]
	if east.Total != 3 || east.Unhealthy != 3 || east.AffectedCustomers != 2 {
		t.Errorf("us-east-1: total=%d unhealthy=%d customers=%d, want 3/3/2 (customers counted distinctly)",
			east.Total, east.Unhealthy, east.AffectedCustomers)
	}
	central := stats["us-central1"]
	if central.Total != 1 || central.Unhealthy != 0 || central.AffectedCustomers != 0 {
		t.Errorf("us-central1: total=%d unhealthy=%d customers=%d, want 1/0/0",
			central.Total, central.Unhealthy, central.AffectedCustomers)
	}
}

// A node whose probe panicked produces no update this round, so the aggregation
// must fall back to the status from the snapshot.
func TestAggregateRegionsFallsBackToSnapshot(t *testing.T) {
	nodes := []model.Node{
		{IPAddress: "10.0.0.1", RegionID: "us-east-1", CustomerID: "a", Status: model.StatusUnhealthy},
		{IPAddress: "10.0.0.2", RegionID: "us-east-1", CustomerID: "b", Status: model.StatusHealthy},
	}
	updates := []model.NodeHealthUpdate{
		{IPAddress: "10.0.0.2", Status: model.StatusUnhealthy},
	}

	stats := aggregateRegions(nodes, updates)
	if got := stats["us-east-1"]; got.Total != 2 || got.Unhealthy != 2 || got.AffectedCustomers != 2 {
		t.Errorf("total=%d unhealthy=%d customers=%d, want 2/2/2",
			got.Total, got.Unhealthy, got.AffectedCustomers)
	}
}

// Region alerting: both the X% and the Y-customers condition must hold, and hold
// for N consecutive rounds, before an alert fires. Both bounds are strict.
func TestDecideRegions(t *testing.T) {
	const region = "us-east-1"
	const pct, minCustomers, breachThreshold = 20, 2, 3

	tests := []struct {
		name      string
		stat      regionStat
		wantFires bool // whether the condition counts as holding (produces a counter row)
	}{
		{name: "percentage too low", stat: regionStat{Total: 10, Unhealthy: 1, AffectedCustomers: 3}},
		{name: "percentage exactly at the bound does not fire", stat: regionStat{Total: 10, Unhealthy: 2, AffectedCustomers: 3}},
		{name: "percentage met but only 1 customer affected", stat: regionStat{Total: 10, Unhealthy: 9, AffectedCustomers: 1}},
		{name: "customer count exactly at the bound does not fire", stat: regionStat{Total: 10, Unhealthy: 9, AffectedCustomers: 2}},
		{name: "both conditions met", stat: regionStat{Total: 10, Unhealthy: 9, AffectedCustomers: 3}, wantFires: true},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			out := decideRegions(
				map[string]regionStat{region: testCase.stat}, nil, pct, minCustomers, breachThreshold)
			if got := len(out.Upserts) > 0; got != testCase.wantFires {
				t.Errorf("condition holds=%v, want %v", got, testCase.wantFires)
			}
			if len(out.Down) > 0 {
				t.Errorf("the first round must not alert (threshold is %d rounds)", breachThreshold)
			}
		})
	}
}

func TestRegionAlertSequence(t *testing.T) {
	const region = "us-east-1"
	const pct, minCustomers, breachThreshold = 20, 2, 3

	firing := map[string]regionStat{region: {Total: 4, Unhealthy: 4, AffectedCustomers: 3}}
	calm := map[string]regionStat{region: {Total: 4, Unhealthy: 0}}

	// existing models the current rows in the database: upserted rows stick
	// around, deleted ones do not.
	var existing []model.RegionAlert
	round := func(stats map[string]regionStat) regionOutcome {
		out := decideRegions(stats, existing, pct, minCustomers, breachThreshold)
		existing = out.Upserts
		return out
	}

	steps := []struct {
		name          string
		stats         map[string]regionStat
		wantDown      bool
		wantRecovered bool
	}{
		{name: "condition holds, round 1", stats: firing},
		{name: "condition holds, round 2", stats: firing},
		{name: "condition holds, round 3 fires the alert", stats: firing, wantDown: true},
		{name: "round 4 does not re-alert", stats: firing},
		{name: "condition lifts, emits recovery", stats: calm, wantRecovered: true},
		{name: "counting restarts, round 1", stats: firing},
		{name: "counting restarts, round 2", stats: firing},
		{name: "counting restarts, round 3 alerts again", stats: firing, wantDown: true},
	}

	for _, step := range steps {
		out := round(step.stats)
		if got := len(out.Down) > 0; got != step.wantDown {
			t.Errorf("%s: down=%v, want %v", step.name, got, step.wantDown)
		}
		if got := len(out.Recovered) > 0; got != step.wantRecovered {
			t.Errorf("%s: recovered=%v, want %v", step.name, got, step.wantRecovered)
		}
	}
}

// The condition lifts before reaching the threshold: reset silently, emit nothing
// (this is the flapping filter).
func TestRegionBreachAbortedBeforeThreshold(t *testing.T) {
	const region = "us-east-1"
	firing := map[string]regionStat{region: {Total: 4, Unhealthy: 4, AffectedCustomers: 3}}
	calm := map[string]regionStat{region: {Total: 4, Unhealthy: 0}}

	out := decideRegions(firing, nil, 20, 2, 3)
	out = decideRegions(firing, out.Upserts, 20, 2, 3) // only held for 2 rounds
	if len(out.Down) > 0 {
		t.Fatal("round 2 must not alert")
	}

	out = decideRegions(calm, out.Upserts, 20, 2, 3)
	if len(out.Recovered) > 0 {
		t.Error("no alert was ever sent, so no recovery event should be either")
	}
	if len(out.Deletes) != 1 {
		t.Error("lifting the condition should delete the counter row")
	}
}

// Every node in the region was deleted: prune the leftover row silently, no
// recovery event.
func TestRegionPrunedWhenNoNodes(t *testing.T) {
	existing := []model.RegionAlert{
		{RegionID: "us-east-1", ConsecutiveFailureCount: 5, Alerted: true},
	}
	out := decideRegions(map[string]regionStat{}, existing, 20, 2, 3)

	if len(out.Deletes) != 1 {
		t.Errorf("should prune 1 leftover row, got %d", len(out.Deletes))
	}
	if len(out.Recovered) > 0 {
		t.Error("the nodes are gone, so no recovery event should fire")
	}
}
