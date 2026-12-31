package recordings

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func entries(t *testing.T, dir string) []string {
	t.Helper()
	items, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, item := range items {
		names = append(names, item.Name())
	}
	return names
}

func TestValidateDirectoryFailsClosed(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative", filepath.Join(dir, "missing"), file} {
		if ValidateDirectory(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
		if _, err := NewFiles(bad); err == nil {
			t.Errorf("NewFiles accepted %q", bad)
		}
	}
	if err := ValidateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Fatalf("the write probe was left behind: %v", names)
	}
}

func TestFilesPublishOnlyCompleteWrites(t *testing.T) {
	dir := t.TempDir()
	files, err := NewFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, broken := uuid.New(), errors.New("body broke off")
	err = files.Write(id, func(out io.Writer) error {
		_, _ = out.Write([]byte("partial"))
		if _, err := files.Open(id); err == nil {
			t.Error("a partial write is readable")
		}
		return broken
	})
	if !errors.Is(err, broken) || len(entries(t, dir)) != 0 {
		t.Fatalf("failed write = %v, left %v", err, entries(t, dir))
	}
	if err := files.Write(id, func(out io.Writer) error { _, err := out.Write([]byte("sealed")); return err }); err != nil {
		t.Fatal(err)
	}
	if names := entries(t, dir); !slices.Equal(names, []string{id.String() + ".rec"}) {
		t.Fatalf("files = %v", names)
	}
	// A crash can also leave a temporary file; Remove covers both, repeatedly.
	if err := os.WriteFile(files.temporaryPath(id), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := files.Remove(id); err != nil || len(entries(t, dir)) != 0 {
			t.Fatalf("remove = %v, left %v", err, entries(t, dir))
		}
	}
}

type cleanerStore struct {
	domain.RecordingStore
	removable []uuid.UUID
	before    time.Time
}

func (s *cleanerStore) RemovableRecordings(_ context.Context, before time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	s.before = before
	out := []uuid.UUID{}
	for _, id := range s.removable {
		if id.String() > after.String() && len(out) < limit {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *cleanerStore) RecordingFileRemoved(_ context.Context, id uuid.UUID, _ time.Time) error {
	s.removable = slices.DeleteFunc(slices.Clone(s.removable), func(item uuid.UUID) bool { return item == id })
	return nil
}

type stubbornBlobs struct {
	Blobs
	stuck   uuid.UUID
	removed int
}

func (b *stubbornBlobs) Remove(id uuid.UUID) error {
	if id == b.stuck {
		return errors.New("disk error")
	}
	b.removed++
	return nil
}

func TestCleanerKeepsFailuresForRetryWithoutBlockingOthers(t *testing.T) {
	store := &cleanerStore{}
	for range 2*cleanBatchSize + 5 {
		store.removable = append(store.removable, uuid.New())
	}
	slices.SortFunc(store.removable, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	blobs := &stubbornBlobs{stuck: store.removable[0]}
	cleaner := NewCleaner(store, blobs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	cleaner.Clean(context.Background(), now)
	if blobs.removed != 2*cleanBatchSize+4 || !slices.Equal(store.removable, []uuid.UUID{blobs.stuck}) {
		t.Fatalf("removed %d, remaining %d", blobs.removed, len(store.removable))
	}
	// Uploads still inside their transfer limit are never treated as abandoned.
	if now.Sub(store.before) <= MaxTransferTime {
		t.Fatalf("abandoned cutoff = %v", now.Sub(store.before))
	}
	blobs.stuck = uuid.Nil
	cleaner.Clean(context.Background(), now)
	if len(store.removable) != 0 {
		t.Fatal("failed removal was not retried")
	}
}

func TestCleanerRunsWhenWokenAndStops(t *testing.T) {
	(*Cleaner)(nil).Wake()
	passes := make(chan struct{}, 10)
	cleaner := NewCleaner(passStore{passes: passes}, &stubbornBlobs{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cleaner.Run(ctx); close(done) }()
	wait := func(signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatal("cleaner did not respond")
		}
	}
	wait(passes)
	cleaner.Wake()
	wait(passes)
	cancel()
	wait(done)
}

type passStore struct {
	domain.RecordingStore
	passes chan struct{}
}

func (s passStore) RemovableRecordings(context.Context, time.Time, uuid.UUID, int) ([]uuid.UUID, error) {
	s.passes <- struct{}{}
	return nil, nil
}
