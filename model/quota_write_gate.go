package model

import (
	"database/sql"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Wait for a busy row before GORM checks out a connection. The database
// still serializes writers on other replicas and owns every transaction.
// No deltas are stored here. Every caller executes its own original write.
var userQuotaWrites, channelUsageWrites quotaWriteGate

type quotaWriteKey struct {
	pool *sql.DB
	id   int
}

type quotaWriter struct {
	turn chan struct{}
	refs int // current writer and waiters
}

type quotaWriteGate struct {
	mu   sync.Mutex
	rows map[quotaWriteKey]*quotaWriter
}

// lock is only for standalone writes. A transaction or pinned connection
// must never wait here: it may already hold a row or connection we need.
func (g *quotaWriteGate) lock(db *gorm.DB, id int) func() {
	if db != DB || id <= 0 || (!common.UsingMainDatabase(common.DatabaseTypeMySQL) && !common.UsingMainDatabase(common.DatabaseTypePostgreSQL)) {
		return func() {}
	}
	conn := db.Statement.ConnPool
	if prepared, ok := conn.(*gorm.PreparedStmtDB); ok {
		conn = prepared.ConnPool
	}
	pool, ok := conn.(*sql.DB)
	if !ok {
		return func() {}
	}

	key := quotaWriteKey{pool: pool, id: id}
	g.mu.Lock()
	row := g.rows[key]
	if row == nil {
		// Keep unrelated keys independent. At capacity, let the database
		// arbitrate additional rows just as it did without this optimization.
		if len(g.rows) >= 4096 {
			g.mu.Unlock()
			return func() {}
		}
		if g.rows == nil {
			g.rows = make(map[quotaWriteKey]*quotaWriter)
		}
		// Claim the uncontended turn before publishing the row. Otherwise
		// a newly scheduled waiter can overtake the first balance update.
		row = &quotaWriter{turn: make(chan struct{}, 1), refs: 1}
		row.turn <- struct{}{}
		g.rows[key] = row
		g.mu.Unlock()
	} else {
		row.refs++
		g.mu.Unlock()
		row.turn <- struct{}{}
	}
	return func() {
		<-row.turn
		g.mu.Lock()
		row.refs--
		if row.refs == 0 {
			delete(g.rows, key)
		}
		g.mu.Unlock()
	}
}
