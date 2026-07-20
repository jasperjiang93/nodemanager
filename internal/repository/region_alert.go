package repository

// region_alerts table, used by the checker.
// Row exists = the condition is currently holding; alerted = an alert was already
// sent. The decision logic lives in internal/health.

import (
	"context"
	"fmt"

	"nodemanager/internal/model"
)

func (r *NodeRepository) ListRegionAlerts(ctx context.Context) ([]model.RegionAlert, error) {
	alerts := []model.RegionAlert{}
	err := r.db.SelectContext(ctx, &alerts,
		`SELECT region_id, consecutive_failure_count, alerted FROM region_alerts`)
	if err != nil {
		return nil, fmt.Errorf("list region alerts: %w", err)
	}
	return alerts, nil
}

// UpsertRegionAlerts writes the counters and alert flags computed in Go.
// EXCLUDED is just the incoming value -- the database does no arithmetic of its own.
func (r *NodeRepository) UpsertRegionAlerts(ctx context.Context, alerts []model.RegionAlert) error {
	if len(alerts) == 0 {
		return nil
	}

	// Each column becomes its own array, which is what unnest expands back into rows.
	regionIDs := make([]string, len(alerts))
	failureCounts := make([]int, len(alerts))
	alertedFlags := make([]bool, len(alerts))
	for i, alert := range alerts {
		regionIDs[i] = alert.RegionID
		failureCounts[i] = alert.ConsecutiveFailureCount
		alertedFlags[i] = alert.Alerted
	}

	const query = `
		INSERT INTO region_alerts (region_id, consecutive_failure_count, alerted)
		SELECT * FROM unnest($1::text[], $2::int[], $3::boolean[])
		ON CONFLICT (region_id) DO UPDATE
		SET consecutive_failure_count = EXCLUDED.consecutive_failure_count,
		    alerted                   = EXCLUDED.alerted`

	if _, err := r.db.ExecContext(ctx, query, regionIDs, failureCounts, alertedFlags); err != nil {
		return fmt.Errorf("upsert region alerts: %w", err)
	}
	return nil
}

func (r *NodeRepository) DeleteRegionAlerts(ctx context.Context, regionIDs []string) error {
	if len(regionIDs) == 0 {
		return nil
	}

	const query = `DELETE FROM region_alerts WHERE region_id = ANY($1::text[])`
	if _, err := r.db.ExecContext(ctx, query, regionIDs); err != nil {
		return fmt.Errorf("delete region alerts: %w", err)
	}
	return nil
}
