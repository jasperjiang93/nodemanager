// Package model holds the data shapes the rest of the program speaks in. It has
// no behaviour: no database access, no decisions. Keeping these here rather than
// in repository is what lets the state machine in internal/health compute on them
// without importing the persistence layer at all.
package model

import "time"

const (
	StatusHealthy   = "healthy"
	StatusUnhealthy = "unhealthy"
)

// Node is a monitored machine. IPAddress is both the primary key and the probe target.
type Node struct {
	IPAddress               string     `db:"ip_address"`
	CustomerID              string     `db:"customer_id"`
	RegionID                string     `db:"region_id"`
	Status                  string     `db:"status"`
	LastCheckTime           *time.Time `db:"last_check_time"`
	LastSuccessTime         *time.Time `db:"last_success_time"`
	ConsecutiveFailureCount int        `db:"consecutive_failure_count"`
}

// NodeHealthUpdate is one node's new state, computed from a probe result.
// OldStatus is not a column -- it is carried along so the caller can tell whether
// this write crosses an alerting boundary.
type NodeHealthUpdate struct {
	IPAddress       string
	OldStatus       string
	Status          string
	Count           int
	LastCheckTime   time.Time
	LastSuccessTime *time.Time
}
