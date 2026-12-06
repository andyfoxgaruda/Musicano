// Package discovery analyzes local recordings and ranks candidates using audio
// similarity and private, per-user listening signals.
package discovery

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os/exec"
	"sync/atomic"
	"time"
)

const modelVersion = "musicano-pcm-1"

type Service struct {
	db     *sql.DB
	open   func(context.Context, int64) (io.ReadCloser, error)
	ffmpeg string
	wake   chan struct{}
	active atomic.Int64
	// Only the single analysis worker advances this cursor.
	scanAfter int64
}

func New(db *sql.DB, open func(context.Context, int64) (io.ReadCloser, error), ffmpeg string) *Service {
	return &Service{db: db, open: open, ffmpeg: ffmpeg, wake: make(chan struct{}, 1)}
}

func (s *Service) Migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS discovery_schema (
  version INTEGER PRIMARY KEY
);
CREATE TABLE IF NOT EXISTS audio_analysis (
  digest TEXT NOT NULL,
  model TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('ready','failed')),
  vector TEXT,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(digest, model)
);
CREATE TABLE IF NOT EXISTS analysis_control (
  id INTEGER PRIMARY KEY CHECK(id=1),
  paused INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO analysis_control(id) VALUES(1);
CREATE TABLE IF NOT EXISTS listening_events (
  id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  track_id INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  position_ms INTEGER NOT NULL,
  origin TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT 'local',
  client_id TEXT,
  created_at INTEGER NOT NULL,
  UNIQUE(user_id, client_id)
);
CREATE INDEX IF NOT EXISTS listening_user_recent ON listening_events(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS listening_user_track ON listening_events(user_id,track_id,created_at DESC);
CREATE TABLE IF NOT EXISTS track_favourites (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  track_id INTEGER NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY(user_id,track_id)
);
INSERT OR IGNORE INTO discovery_schema(version) VALUES(1);
CREATE TABLE IF NOT EXISTS recommendation_settings (
  user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  discovery REAL NOT NULL,
  diversity REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS radio_sessions (
  id TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  seed_id INTEGER REFERENCES tracks(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS radio_expiry ON radio_sessions(expires_at);
INSERT OR IGNORE INTO discovery_schema(version) VALUES(2);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Notify requests another look at the library without starting another worker.
func (s *Service) Notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) Run(ctx context.Context) {
	if s.ffmpeg == "" || s.open == nil {
		return
	}
	if _, err := exec.LookPath(s.ffmpeg); err != nil {
		slog.Warn("audio analysis executable is unavailable")
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		worked, err := s.analyzeNext(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("audio analysis queue unavailable", "error", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-ticker.C:
		}
	}
}
