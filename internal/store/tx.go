package store

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// querier is what *sql.DB and *sql.Tx have in common.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txKey struct{}

// txChanged is carried beside a transaction. A write inside it that changes
// plays or media sets it, and gen moves once the transaction commits: never
// before, or a cache rebuilt in between would keep the old rows under the
// new number until the next change.
type txChanged struct{}

// changed notes that plays or media changed, so cached answers built from
// them are rebuilt. Inside InTx it waits for the commit.
func (s *Store) changed(ctx context.Context) {
	if f, ok := ctx.Value(txChanged{}).(*atomic.Bool); ok {
		f.Store(true)
		return
	}
	s.gen.Add(1)
}

// q returns the transaction carried by ctx, or the database.
func (s *Store) q(ctx context.Context) querier {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return s.DB
}

// InTx runs fn in one transaction, committed if fn returns nil. Bulk imports
// use it because one commit per batch is far faster than one per row. Keep
// network calls out of fn, since it holds SQLite's single write lock.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, nested := ctx.Value(txKey{}).(*sql.Tx); nested {
		return fn(ctx)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	dirty := new(atomic.Bool)
	inner := context.WithValue(context.WithValue(ctx, txKey{}, tx), txChanged{}, dirty)
	if err := fn(inner); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if dirty.Load() {
		s.gen.Add(1)
	}
	return nil
}

// How long a transaction keeps waiting for its turn to write.
const beginWait = 2 * time.Minute

// begin takes the write lock, waiting through another writer. Nothing has run
// yet when this fails, so trying again is always safe.
func (s *Store) begin(ctx context.Context) (*sql.Tx, error) {
	deadline := time.Now().Add(beginWait)
	for {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err == nil || !isBusy(err) || time.Now().After(deadline) {
			return tx, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// IsBusy reports whether another writer held the database for too long.
func IsBusy(err error) bool { return isBusy(err) }

func isBusy(err error) bool {
	return errors.Is(err, sqlite3.BUSY) // includes its extended codes
}
