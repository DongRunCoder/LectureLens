package db

import (
	"context"
	"log/slog"
	"time"
)

func (s *Store) maintainWAL(ctx context.Context) {
	defer s.maintenance.Done()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick, cancel := context.WithTimeout(ctx, 2*time.Second)
			complete, err := s.passiveCheckpoint(tick)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("SQLite passive checkpoint deferred", "err", err)
			} else if !complete {
				slog.Debug("SQLite passive checkpoint deferred while busy")
			}
		}
	}
}
func (s *Store) passiveCheckpoint(ctx context.Context) (bool, error) {
	// Avoid waiting for the writer or occupying its mutex during disk I/O.
	if !s.writeMu.TryLock() {
		return false, nil
	}
	s.writeMu.Unlock()
	if s.db.Stats().InUse > 1 {
		return false, nil
	}
	var busy, frames, done int
	err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done)
	return err == nil && busy == 0 && frames == done, err
}
