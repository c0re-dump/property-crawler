// Package store is all database access (PostgreSQL via pgx). Other packages
// never write SQL themselves.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/c0re-dump/property-crawler/migrations"
)

type Store struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: connecting to database: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

// Migrate brings the schema up to date using the embedded migrations.
func (s *Store) Migrate(ctx context.Context) error {
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.UpContext(ctx, db, ".")
}

// ---------------------------------------------------------------- units

// UnitKey identifies a unit by its imot.bg slugs.
type UnitKey struct {
	Deal, Region, Neighbourhood, Type string
}

func (k UnitKey) String() string {
	return k.Deal + "/" + k.Region + "/" + k.Neighbourhood + "/" + k.Type
}

type Unit struct {
	ID int64
	UnitKey
	Active bool
}

// SyncUnits makes the units table match the config: listed units are created
// or re-activated, all others are deactivated (their data is kept).
// It returns the active units.
func (s *Store) SyncUnits(ctx context.Context, keys []UnitKey) ([]Unit, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	ids := make([]int64, 0, len(keys))
	for _, k := range keys {
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO units (deal, region, neighbourhood, prop_type) VALUES ($1, $2, $3, $4)
			ON CONFLICT (deal, region, neighbourhood, prop_type) DO UPDATE SET active = true
			RETURNING id`, k.Deal, k.Region, k.Neighbourhood, k.Type).Scan(&id)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if _, err := tx.Exec(ctx, `UPDATE units SET active = false WHERE NOT (id = ANY($1))`, ids); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.ActiveUnits(ctx)
}

func (s *Store) ActiveUnits(ctx context.Context) ([]Unit, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, deal, region, neighbourhood, prop_type, active
		FROM units WHERE active ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Unit, error) {
		var u Unit
		err := r.Scan(&u.ID, &u.Deal, &u.Region, &u.Neighbourhood, &u.Type, &u.Active)
		return u, err
	})
}

// ---------------------------------------------------------------- sweeps

type SweepKind string

const (
	Full  SweepKind = "full"
	Quick SweepKind = "quick"
)

type SweepStatus string

const (
	SweepRunning    SweepStatus = "running"
	SweepComplete   SweepStatus = "complete"   // every page was read
	SweepIncomplete SweepStatus = "incomplete" // stopped early (page limit); results saved, nothing removed
	SweepFailed     SweepStatus = "failed"     // an error stopped it; nothing saved
)

func (s *Store) StartSweep(ctx context.Context, unitID int64, kind SweepKind) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO sweeps (unit_id, kind) VALUES ($1, $2) RETURNING id`, unitID, kind).Scan(&id)
	return id, err
}

// SweepOutcome is what gets recorded when a sweep ends.
type SweepOutcome struct {
	Status   SweepStatus
	Pages    int
	Expected int // -1 = unknown
	Seen     int
	Applied  Applied // what the tracker changed
	Err      error
}

func (s *Store) FinishSweep(ctx context.Context, id int64, o SweepOutcome) error {
	var errText *string
	if o.Err != nil {
		e := o.Err.Error()
		errText = &e
	}
	var expected *int
	if o.Expected >= 0 {
		expected = &o.Expected
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE sweeps SET status = $2, finished_at = now(), pages = $3, expected = $4, seen = $5,
			new_count = $6, price_changes = $7, removed = $8, reappeared = $9, error = $10
		WHERE id = $1`,
		id, o.Status, o.Pages, expected, o.Seen,
		o.Applied.New, o.Applied.PriceChanges, o.Applied.Removed, o.Applied.Reappeared, errText)
	return err
}

// FailInterruptedSweeps marks sweeps left "running" by a crash or restart as failed.
func (s *Store) FailInterruptedSweeps(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sweeps SET status = 'failed', finished_at = now(), error = 'interrupted (process stopped)'
		WHERE status = 'running'`)
	return tag.RowsAffected(), err
}

// SweepTimes is what the scheduler needs to decide what is due for a unit.
type SweepTimes struct {
	LastFullComplete *time.Time // start of the last complete full sweep
	LastFullAttempt  *time.Time // start of the last full sweep, whatever its outcome
	LastAny          *time.Time // start of the last sweep of any kind
}

func (s *Store) SweepTimes(ctx context.Context, unitID int64) (SweepTimes, error) {
	var t SweepTimes
	err := s.pool.QueryRow(ctx, `
		SELECT
			max(started_at) FILTER (WHERE kind = 'full' AND status = 'complete'),
			max(started_at) FILTER (WHERE kind = 'full'),
			max(started_at)
		FROM sweeps WHERE unit_id = $1`, unitID).Scan(&t.LastFullComplete, &t.LastFullAttempt, &t.LastAny)
	return t, err
}
