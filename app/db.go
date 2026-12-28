package app

import (
	"context"
	"os"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

const schema = `
CREATE TABLE IF NOT EXISTS trades (
  id          bigserial PRIMARY KEY,
  executed_at timestamp NOT NULL,
  level       text NOT NULL DEFAULT '',
  sl_pips     double precision NOT NULL CHECK (sl_pips > 0),
  tp_pips     double precision NOT NULL CHECK (tp_pips > 0),
  result      text NOT NULL CHECK (result IN ('profit','loss')),
  notes       text NOT NULL DEFAULT '',
  chart_img   bytea,
  zoom_img    bytea,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS trades_executed_at ON trades (executed_at);`

var (
	poolMu sync.Mutex
	pool   *pgxpool.Pool
)

// db returns the shared pool, creating it (and the table) on first use.
// A failed attempt is retried on the next request instead of being cached.
func db(ctx context.Context) (*pgxpool.Pool, error) {
	poolMu.Lock()
	defer poolMu.Unlock()
	if pool != nil {
		return pool, nil
	}
	p, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		return nil, err
	}
	if _, err := p.Exec(ctx, schema); err != nil {
		p.Close()
		return nil, err
	}
	pool = p
	return pool, nil
}
