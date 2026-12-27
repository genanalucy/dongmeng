package main

import (
	"context"
	"log/slog"
	"time"
)

// Refresh tokens live 30 days. A family is pruned once its last token has
// been expired for refreshPruneGrace, so a just-expired family can still be
// looked at for a while.
const (
	refreshPruneInterval = time.Hour
	refreshPruneGrace    = 7 * 24 * time.Hour
	refreshPruneBatch    = 500
	// A run stops after this many full batches and picks up an hour later, so
	// a large backlog never holds the database for long.
	refreshPruneMaxBatches = 20
)

type refreshFamilyPruner interface {
	PruneDeadRefreshFamilies(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// pruneRefreshTokens runs one pruning pass at start-up (after a minute) and
// then every interval until ctx ends. Several instances may run it at once:
// the delete is idempotent.
func pruneRefreshTokens(ctx context.Context, store refreshFamilyPruner, logger *slog.Logger, now func() time.Time) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pruneRefreshTokensOnce(ctx, store, logger, now())
		timer.Reset(refreshPruneInterval)
	}
}

// pruneRefreshTokensOnce deletes dead families in batches; it returns the
// number of rows deleted.
func pruneRefreshTokensOnce(ctx context.Context, store refreshFamilyPruner, logger *slog.Logger, now time.Time) int64 {
	var total int64
	cutoff := now.Add(-refreshPruneGrace)
	for batch := 0; batch < refreshPruneMaxBatches; batch++ {
		deleted, err := store.PruneDeadRefreshFamilies(ctx, cutoff, refreshPruneBatch)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("prune expired refresh tokens failed", "error", err)
			}
			break
		}
		total += deleted
		if deleted == 0 {
			break
		}
	}
	if total > 0 {
		logger.Info("pruned expired refresh tokens", "rows", total)
	}
	return total
}
