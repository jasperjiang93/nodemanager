package repository

// nodes table: read a full snapshot at the start of every round, write the whole
// batch back at the end. The checker is the only writer, so the write-back needs
// no optimistic locking -- it just overwrites.

import (
	"context"
	"fmt"
	"time"

	"nodemanager/internal/model"
)

func (r *NodeRepository) ListAll(ctx context.Context) ([]model.Node, error) {
	const query = `
		SELECT ip_address, customer_id, region_id, status,
		       last_check_time, last_success_time, consecutive_failure_count
		FROM nodes
		ORDER BY ip_address`

	nodes := []model.Node{}
	if err := r.db.SelectContext(ctx, &nodes, query); err != nil {
		return nil, fmt.Errorf("list all nodes: %w", err)
	}
	return nodes, nil
}

// UpdateNodeHealth writes back every node's new values in one shot.
// unnest folds N rows into a single statement, so even 5000 nodes cost one round trip.
func (r *NodeRepository) UpdateNodeHealth(ctx context.Context, updates []model.NodeHealthUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	// Each column becomes its own array, which is what unnest expands back into rows.
	ipAddresses := make([]string, len(updates))
	statuses := make([]string, len(updates))
	failureCounts := make([]int, len(updates))
	lastCheckTimes := make([]time.Time, len(updates))
	lastSuccessTimes := make([]*time.Time, len(updates))
	for i, update := range updates {
		ipAddresses[i] = update.IPAddress
		statuses[i] = update.Status
		failureCounts[i] = update.Count
		lastCheckTimes[i] = update.LastCheckTime
		lastSuccessTimes[i] = update.LastSuccessTime
	}

	const query = `
		UPDATE nodes n SET
			status                    = u.status,
			consecutive_failure_count = u.count,
			last_check_time           = u.last_check_time,
			last_success_time         = u.last_success_time
		FROM unnest($1::text[], $2::text[], $3::int[], $4::timestamptz[], $5::timestamptz[])
			AS u(ip_address, status, count, last_check_time, last_success_time)
		WHERE n.ip_address = u.ip_address`

	if _, err := r.db.ExecContext(ctx, query, ipAddresses, statuses, failureCounts, lastCheckTimes, lastSuccessTimes); err != nil {
		return fmt.Errorf("update node health: %w", err)
	}
	return nil
}
