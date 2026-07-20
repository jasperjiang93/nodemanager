package model

// RegionAlert is the persisted state of one region's alert: the row exists while
// the outage condition is holding, ConsecutiveFailureCount is how many rounds it
// has held, and Alerted records whether an alert was already sent.
type RegionAlert struct {
	RegionID                string `db:"region_id"`
	ConsecutiveFailureCount int    `db:"consecutive_failure_count"`
	Alerted                 bool   `db:"alerted"`
}
