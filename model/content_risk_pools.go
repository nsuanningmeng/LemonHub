package model

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type sqlPoolBudget struct {
	open, idle int
	lifetime   time.Duration
}

func (b sqlPoolBudget) apply(db *sql.DB) {
	db.SetMaxOpenConns(b.open)
	db.SetMaxIdleConns(b.idle)
	db.SetConnMaxLifetime(b.lifetime)
}

// Both read pools connect to the primary. Only point reads outside a
// transaction use them. All writes and transactional checks stay on DB/tx.
type riskReadPools struct {
	primary, admission, review *gorm.DB
}

var riskPools atomic.Pointer[riskReadPools]

func (p *riskReadPools) close() error {
	if p == nil {
		return nil
	}
	return errors.Join(closeDB(p.admission), closeDB(p.review))
}

// Split the existing connection budget before dialing, after migrations.
// Keep at least eight primary connections. A zero open limit means unlimited,
// so there is no finite budget to split. SQLite keeps one database handle.
func openRiskReadPools(db *gorm.DB, dialect common.DatabaseType, total sqlPoolBudget, open func() (*gorm.DB, error)) (*riskReadPools, error) {
	if total.open < 12 || (dialect != common.DatabaseTypeMySQL && dialect != common.DatabaseTypePostgreSQL) {
		return nil, nil
	}
	main, err := db.DB()
	if err != nil {
		return nil, err
	}
	reader := sqlPoolBudget{open: min(12, total.open/6), lifetime: total.lifetime}
	if total.idle >= 3 {
		reader.idle = min(reader.open, max(1, total.idle/6))
	}
	remaining := total
	remaining.open -= 2 * reader.open
	remaining.idle -= 2 * reader.idle
	remaining.apply(main)

	openReader := func() (*gorm.DB, error) {
		handle, err := open()
		if err != nil {
			return handle, err
		}
		pool, err := handle.DB()
		if err != nil {
			return handle, err
		}
		reader.apply(pool)
		if common.DebugEnabled {
			handle = handle.Debug()
		}
		return handle, nil
	}
	p := &riskReadPools{primary: db}
	p.admission, err = openReader()
	if err == nil {
		p.review, err = openReader()
	}
	if err != nil {
		// A partial reservation would starve the remaining primary work.
		closeErr := p.close()
		total.apply(main)
		return nil, errors.Join(err, closeErr)
	}
	return p, nil
}

// Never fall back on an individual query error. With a dedicated pool,
// saturation or a failed read must be reported to that operation's caller.
func admissionDB() *gorm.DB {
	if p := riskPools.Load(); p != nil && p.primary == DB {
		return p.admission
	}
	return DB
}

func reviewDB() *gorm.DB {
	if p := riskPools.Load(); p != nil && p.primary == DB {
		return p.review
	}
	return DB
}

// RiskPoolStats reports process-wide usage. Shared connections are counted
// once. database/sql provides cumulative wait time and count without SQL.
func RiskPoolStats() map[string]int64 {
	out := map[string]int64{"sql_pools_isolated": 0}
	add := func(prefix string, db *gorm.DB) {
		if db == nil {
			return
		}
		pool, err := db.DB()
		if err != nil {
			return
		}
		s := pool.Stats()
		out[prefix+"max_open"] = int64(s.MaxOpenConnections)
		out[prefix+"open"] = int64(s.OpenConnections)
		out[prefix+"in_use"] = int64(s.InUse)
		out[prefix+"idle"] = int64(s.Idle)
		out[prefix+"wait_count"] = s.WaitCount
		out[prefix+"wait_ms"] = s.WaitDuration.Milliseconds()
	}
	add("sql_main_", DB)
	if p := riskPools.Load(); p != nil && p.primary == DB {
		out["sql_pools_isolated"] = 1
		add("sql_admission_", p.admission)
		add("sql_review_", p.review)
	}
	return out
}
