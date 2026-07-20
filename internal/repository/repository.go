// Package repository only moves data: read rows out, write values the caller
// already computed back in. The state machine (counters, threshold checks,
// transition detection) lives in internal/health.
//
// Files are split per table:
//
//	node.go          nodes table -- snapshot read + bulk write-back each round
//	region_alert.go  region_alerts table -- persisted state of region-level alerts
package repository

import "github.com/jmoiron/sqlx"

type NodeRepository struct {
	db *sqlx.DB
}

func NewNodeRepository(db *sqlx.DB) *NodeRepository {
	return &NodeRepository{db: db}
}
