//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/recordings"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestHistoryRecordingsPersistence covers the 000021 metadata lifecycle against
// isolated PostgreSQL, with real files so that rows and files are checked
// together.
func TestHistoryRecordingsPersistence(t *testing.T) {
	dsn := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: dsn, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply recording test migrations")
	}
	db, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal("open isolated recording test database")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("open recording fixture pool")
	}
	t.Cleanup(raw.Close)
	ownerID, otherID, leavingID := insertHistoryUser(t, ctx, raw, "recording-owner"), insertHistoryUser(t, ctx, raw, "recording-other"), insertHistoryUser(t, ctx, raw, "recording-leaving")
	users := []uuid.UUID{ownerID, otherID, leavingID}
	t.Cleanup(func() {
		cleanupContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, statement := range []string{`DELETE FROM history_recordings WHERE user_id = ANY($1)`, `DELETE FROM users WHERE id = ANY($1)`} {
			if _, err := raw.Exec(cleanupContext, statement, users); err != nil {
				t.Error("cleanup recording fixtures")
			}
		}
	})
	dir := t.TempDir()
	files, err := recordings.NewFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	cleaner := recordings.NewCleaner(db, files, slogDiscard())
	now := time.Now().UTC().Truncate(time.Microsecond)
	mac := bytes.Repeat([]byte{7}, 32)
	const quota = 1000

	begin := func(user, session, recording uuid.UUID, size int64) (domain.Recording, bool, error) {
		return db.BeginRecording(ctx, domain.Recording{ID: uuid.New(), UserID: user, SessionID: session, RecordingID: recording, KeyVersion: 1, SizeBytes: size, DurationMS: 5000, ContentType: domain.RecordingContentType, StartedAt: now.Add(-time.Minute), CreatedAt: now}, quota)
	}
	write := func(id uuid.UUID) {
		t.Helper()
		if err := files.Write(id, func(out io.Writer) error { _, err := out.Write([]byte("sealed")); return err }); err != nil {
			t.Fatal(err)
		}
	}
	upload := func(user, session, recording uuid.UUID, size int64) domain.Recording {
		t.Helper()
		reserved, begun, err := begin(user, session, recording, size)
		if err != nil || !begun {
			t.Fatalf("begin = %v, %v", begun, err)
		}
		write(reserved.ID)
		stored, created, err := db.CompleteRecording(ctx, user, reserved.ID, mac, now)
		if err != nil || !created {
			t.Fatalf("complete = %v, %v", created, err)
		}
		return stored
	}
	fileCount := func() int {
		t.Helper()
		items, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	clean := func(at time.Time, want int) {
		t.Helper()
		cleaner.Clean(ctx, at)
		if got := fileCount(); got != want {
			t.Fatalf("files after cleaning = %d, want %d", got, want)
		}
	}

	// The session has never been synced: recordings do not need it.
	sessionID, recordingID := uuid.New(), uuid.New()
	stored := upload(ownerID, sessionID, recordingID, 400)
	if !stored.StartedAt.Equal(now.Add(-time.Minute)) || stored.DurationMS != 5000 || stored.SizeBytes != 400 || !bytes.Equal(stored.ContentMAC, mac) {
		t.Fatalf("stored recording = %+v", stored)
	}

	t.Run("a repeated upload finds the stored recording", func(t *testing.T) {
		existing, begun, err := begin(ownerID, sessionID, recordingID, 400)
		if err != nil || begun || existing.ID != stored.ID || !bytes.Equal(existing.ContentMAC, mac) {
			t.Fatalf("repeat = %+v, %v, %v", existing, begun, err)
		}
	})

	t.Run("reads and deletes are owner scoped", func(t *testing.T) {
		listed, err := db.ListRecordings(ctx, ownerID, sessionID)
		if err != nil || len(listed) != 1 || listed[0].ID != stored.ID {
			t.Fatalf("owner list = %+v, %v", listed, err)
		}
		if listed, err := db.ListRecordings(ctx, otherID, sessionID); err != nil || len(listed) != 0 {
			t.Fatalf("foreign list = %+v, %v", listed, err)
		}
		if _, err := db.RecordingByClientID(ctx, otherID, sessionID, recordingID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign read error = %v", err)
		}
		if err := db.DeleteRecording(ctx, otherID, sessionID, recordingID, now); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign delete error = %v", err)
		}
		if _, _, err := db.CompleteRecording(ctx, otherID, stored.ID, mac, now); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign complete error = %v", err)
		}
	})

	t.Run("concurrent uploads reserve quota and store once", func(t *testing.T) {
		session, recording := uuid.New(), uuid.New()
		first, _, err := begin(ownerID, session, recording, 300)
		if err != nil {
			t.Fatal(err)
		}
		second, begun, err := begin(ownerID, session, recording, 300)
		if err != nil || !begun || second.ID == first.ID {
			t.Fatalf("second begin = %+v, %v, %v", second, begun, err)
		}
		// 400 stored + 2 x 300 reserved is the whole quota.
		if _, _, err := begin(ownerID, session, uuid.New(), 1); !errors.Is(err, domain.ErrRecordingLimitExceeded) {
			t.Fatalf("over quota error = %v", err)
		}
		if listed, err := db.ListRecordings(ctx, ownerID, session); err != nil || len(listed) != 0 {
			t.Fatalf("unfinished uploads are listed: %+v, %v", listed, err)
		}
		if _, created, err := db.CompleteRecording(ctx, ownerID, first.ID, mac, now); err != nil || !created {
			t.Fatalf("first complete = %v, %v", created, err)
		}
		winner, created, err := db.CompleteRecording(ctx, ownerID, second.ID, mac, now)
		if err != nil || created || winner.ID != first.ID {
			t.Fatalf("second complete = %+v, %v, %v", winner, created, err)
		}
		// Dropping the loser frees its reservation; the call never touches a
		// stored recording.
		for _, id := range []uuid.UUID{second.ID, first.ID} {
			if err := db.RecordingFileRemoved(ctx, id, now); err != nil {
				t.Fatal(err)
			}
		}
		if listed, err := db.ListRecordings(ctx, ownerID, session); err != nil || len(listed) != 1 {
			t.Fatalf("stored recording was dropped: %+v, %v", listed, err)
		}
		if err := db.DeleteRecording(ctx, ownerID, session, recording, now); err != nil {
			t.Fatal(err)
		}
		clean(now, 1)
	})

	t.Run("delete is final, repeatable, and removes the file", func(t *testing.T) {
		session, recording := uuid.New(), uuid.New()
		deleted := upload(ownerID, session, recording, 100)
		for range 2 {
			if err := db.DeleteRecording(ctx, ownerID, session, recording, now.Add(time.Second)); err != nil {
				t.Fatalf("delete: %v", err)
			}
		}
		var cleared bool
		if err := raw.QueryRow(ctx, `SELECT duration_ms IS NULL AND started_at IS NULL AND content_mac IS NULL AND file_removed_at IS NULL FROM history_recordings WHERE id=$1`, deleted.ID).Scan(&cleared); err != nil || !cleared {
			t.Fatalf("tombstone cleared = %v, %v", cleared, err)
		}
		clean(now.Add(time.Second), 1)
		if _, _, err := begin(ownerID, session, recording, 100); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("upload after delete error = %v", err)
		}
		if removable, err := db.RemovableRecordings(ctx, now.Add(time.Hour), uuid.Nil, 1000); err != nil {
			t.Fatal(err)
		} else {
			for _, id := range removable {
				if id == deleted.ID {
					t.Fatal("a finished tombstone is still queued")
				}
			}
		}
	})

	t.Run("abandoned uploads are cleaned only after the transfer limit", func(t *testing.T) {
		abandoned, _, err := begin(ownerID, uuid.New(), uuid.New(), 100)
		if err != nil {
			t.Fatal(err)
		}
		write(abandoned.ID)
		clean(now.Add(recordings.MaxTransferTime), 2)
		clean(now.Add(3*recordings.MaxTransferTime), 1)
		var rows int
		if err := raw.QueryRow(ctx, `SELECT count(*) FROM history_recordings WHERE id=$1`, abandoned.ID).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("abandoned rows = %d, %v", rows, err)
		}
	})

	t.Run("session deletion covers unseen sessions and uploads in flight", func(t *testing.T) {
		inFlight, _, err := begin(ownerID, sessionID, uuid.New(), 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyHistoryOperation(ctx, domain.HistoryOperationParams{OperationID: uuid.New(), UserID: ownerID, Kind: domain.HistorySessionDelete, SessionID: sessionID, Now: now.Add(time.Second)}); err != nil {
			t.Fatalf("delete unseen session: %v", err)
		}
		if listed, err := db.ListRecordings(ctx, ownerID, sessionID); err != nil || len(listed) != 0 {
			t.Fatalf("list after session deletion = %+v, %v", listed, err)
		}
		if _, _, err := db.CompleteRecording(ctx, ownerID, inFlight.ID, mac, now.Add(time.Second)); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("late complete error = %v", err)
		}
		if err := db.RecordingFileRemoved(ctx, inFlight.ID, now); err != nil {
			t.Fatal(err)
		}
		if _, _, err := begin(ownerID, sessionID, uuid.New(), 100); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("upload into deleted session error = %v", err)
		}
		if _, _, err := begin(otherID, sessionID, uuid.New(), 100); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("upload into foreign session error = %v", err)
		}
		// The store-level session deletion does the same for a synced session.
		synced, err := db.CreateHistorySession(ctx, historySessionParams(ownerID, now))
		if err != nil {
			t.Fatal(err)
		}
		upload(ownerID, synced.ID, uuid.New(), 100)
		if err := db.DeleteHistorySession(ctx, ownerID, synced.ID, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		clean(now.Add(time.Second), 0)
	})

	t.Run("account deletion removes recordings of that user only", func(t *testing.T) {
		kept, username := uuid.New(), uniqueUsername("recording")
		mustExec(t, ctx, raw, `UPDATE users SET username=$2 WHERE id=$1`, leavingID, username)
		upload(otherID, kept, uuid.New(), 100)
		session := uuid.New()
		upload(leavingID, session, uuid.New(), 100)
		inFlight, _, err := begin(leavingID, session, uuid.New(), 100)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(time.Second)
		if err := db.DeleteAccount(ctx, deleteParams(leavingID, username, at)); err != nil {
			t.Fatalf("delete account: %v", err)
		}
		if _, _, err := db.CompleteRecording(ctx, leavingID, inFlight.ID, mac, at); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("complete after account deletion error = %v", err)
		}
		clean(at, 1)
		if listed, err := db.ListRecordings(ctx, otherID, kept); err != nil || len(listed) != 1 {
			t.Fatalf("other user's recordings = %+v, %v", listed, err)
		}
	})

	t.Run("a user row cannot be dropped from under its files", func(t *testing.T) {
		if _, err := raw.Exec(ctx, `DELETE FROM users WHERE id=$1`, otherID); err == nil {
			t.Fatal("deleting the user orphaned its recording files")
		}
	})
}
