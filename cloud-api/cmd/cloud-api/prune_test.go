package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type pruneStub struct {
	results []int64
	err     error
	cutoffs []time.Time
}

func (s *pruneStub) PruneDeadRefreshFamilies(_ context.Context, cutoff time.Time, limit int) (int64, error) {
	s.cutoffs = append(s.cutoffs, cutoff)
	if limit != refreshPruneBatch {
		return 0, errors.New("unexpected batch size")
	}
	if s.err != nil {
		return 0, s.err
	}
	if len(s.results) == 0 {
		return 0, nil
	}
	next := s.results[0]
	s.results = s.results[1:]
	return next, nil
}

func TestPruneOnceDrainsBatchesWithGrace(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cutoff := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	stub := &pruneStub{results: []int64{900, 40}}
	if total := pruneOnce(context.Background(), "rows", stub.PruneDeadRefreshFamilies, logger, cutoff); total != 940 {
		t.Fatalf("total = %d", total)
	}
	if len(stub.cutoffs) != 3 || !stub.cutoffs[0].Equal(cutoff) {
		t.Fatalf("cutoffs = %v", stub.cutoffs)
	}

	// A backlog stops after the batch cap; an error stops the pass.
	busy := &pruneStub{results: make([]int64, refreshPruneMaxBatches+5)}
	for i := range busy.results {
		busy.results[i] = refreshPruneBatch
	}
	pruneOnce(context.Background(), "rows", busy.PruneDeadRefreshFamilies, logger, cutoff)
	if len(busy.cutoffs) != refreshPruneMaxBatches {
		t.Fatalf("batches = %d", len(busy.cutoffs))
	}
	failing := &pruneStub{err: errors.New("down")}
	if total := pruneOnce(context.Background(), "rows", failing.PruneDeadRefreshFamilies, logger, cutoff); total != 0 || len(failing.cutoffs) != 1 {
		t.Fatalf("failing pass = %d after %d calls", total, len(failing.cutoffs))
	}
}
