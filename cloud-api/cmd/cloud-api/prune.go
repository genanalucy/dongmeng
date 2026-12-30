package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// Refresh tokens live domain.RefreshTTL. A family is pruned once its last token has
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

type pruner interface {
	PruneDeadRefreshFamilies(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	PruneFeedbackMessages(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// pruneExpired runs one pruning pass at start-up (after a minute) and
// then every interval until ctx ends. Several instances may run it at once:
// the delete is idempotent.
func pruneExpired(ctx context.Context, store pruner, logger *slog.Logger, now func() time.Time) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pruneOnce(ctx, "expired refresh tokens", store.PruneDeadRefreshFamilies, logger, now().Add(-refreshPruneGrace))
		pruneOnce(ctx, "old feedback", store.PruneFeedbackMessages, logger, now().Add(-domain.FeedbackRetention))
		timer.Reset(refreshPruneInterval)
	}
}

// pruneOnce deletes in batches; it returns the number of rows deleted.
func pruneOnce(ctx context.Context, what string, prune func(context.Context, time.Time, int) (int64, error), logger *slog.Logger, cutoff time.Time) int64 {
	var total int64
	for batch := 0; batch < refreshPruneMaxBatches; batch++ {
		deleted, err := prune(ctx, cutoff, refreshPruneBatch)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("prune failed", "what", what, "error", err)
			}
			break
		}
		total += deleted
		if deleted == 0 {
			break
		}
	}
	if total > 0 {
		logger.Info("pruned "+what, "rows", total)
	}
	return total
}
