package recordings

import (
	"context"
	"log/slog"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

const (
	// MaxTransferTime bounds one upload or download. abandonedAfter must stay
	// longer, so the cleaner can never remove a file that is being written.
	MaxTransferTime = time.Hour
	abandonedAfter  = 2 * MaxTransferTime

	cleanInterval  = time.Hour
	cleanBatchSize = 100
)

// Cleaner removes the files of deleted recordings and abandoned uploads. A file
// that cannot be removed keeps its row and is retried on every pass.
type Cleaner struct {
	Store  domain.RecordingStore
	Blobs  Blobs
	Logger *slog.Logger
	wake   chan struct{}
}

func NewCleaner(store domain.RecordingStore, blobs Blobs, logger *slog.Logger) *Cleaner {
	return &Cleaner{Store: store, Blobs: blobs, Logger: logger, wake: make(chan struct{}, 1)}
}

// Wake asks Run for a pass now, without waiting for it. A nil Cleaner (feature
// off) ignores it.
func (c *Cleaner) Wake() {
	if c == nil {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Run cleans at start, whenever woken, and hourly until ctx ends.
func (c *Cleaner) Run(ctx context.Context) {
	ticker := time.NewTicker(cleanInterval)
	defer ticker.Stop()
	for {
		c.Clean(ctx, time.Now().UTC())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.wake:
		}
	}
}

// Clean performs one pass over every removable file.
func (c *Cleaner) Clean(ctx context.Context, now time.Time) {
	failed, after := 0, uuid.Nil
	for {
		ids, err := c.Store.RemovableRecordings(ctx, now.Add(-abandonedAfter), after, cleanBatchSize)
		if err != nil {
			if ctx.Err() == nil {
				c.Logger.Error("list removable recordings failed")
			}
			break
		}
		for _, id := range ids {
			after = id
			// The file goes first: if recording that fails, the next pass
			// finds it already missing and only updates the row.
			if c.Blobs.Remove(id) != nil || c.Store.RecordingFileRemoved(ctx, id, now) != nil {
				failed++
			}
		}
		if len(ids) < cleanBatchSize {
			break
		}
	}
	if failed > 0 && ctx.Err() == nil {
		c.Logger.Error("recording files could not be removed and will be retried", "count", failed)
	}
}
