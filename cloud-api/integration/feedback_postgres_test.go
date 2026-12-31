//go:build integration

package integration_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func (f *signInFixture) user(username string) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.raw.QueryRow(f.ctx, `INSERT INTO users(email,username,password_hash) VALUES($1,$2,$3) RETURNING id`, integrationEmail(), username, f.hash).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func TestFeedbackStoreLifecycle(t *testing.T) {
	f := newSignInFixture(t)
	name := uniqueUsername("feedback")
	user, other := f.user(name), f.user(uniqueUsername("other"))
	message := func(owner uuid.UUID, at time.Time) domain.FeedbackMessage {
		return domain.FeedbackMessage{ID: uuid.New(), UserID: owner, Message: strings.Repeat("字", domain.FeedbackMaxCharacters), Diagnostics: strings.Repeat("d", domain.FeedbackMaxDiagnosticsBytes), Platform: "ios", AppVersion: "1.4.0", CreatedAt: at}
	}
	count := func(owner uuid.UUID) (n int) {
		if err := f.raw.QueryRow(f.ctx, `SELECT count(*) FROM feedback_messages WHERE user_id=$1`, owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// One that is past its time goes with the hourly clean-up.
	if err := f.db.CreateFeedbackMessage(f.ctx, message(other, f.now.Add(-domain.FeedbackRetention-time.Hour))); err != nil {
		t.Fatal(err)
	}
	first := message(user, f.now)
	for range 2 { // the second is a retry
		if err := f.db.CreateFeedbackMessage(f.ctx, first); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.PruneFeedbackMessages(f.ctx, f.now.Add(-domain.FeedbackRetention), 500); err != nil {
		t.Fatal(err)
	}
	if count(user) != 1 || count(other) != 0 {
		t.Fatalf("stored %d and %d", count(user), count(other))
	}
	stolen := first
	stolen.UserID = other
	if err := f.db.CreateFeedbackMessage(f.ctx, stolen); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("somebody else's id = %v", err)
	}

	// The limit counts the last 24 hours, and a retry still works at the limit.
	for i := 1; i < domain.FeedbackPerDay; i++ {
		if err := f.db.CreateFeedbackMessage(f.ctx, message(user, f.now.Add(time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	later := f.now.Add(time.Hour)
	var limited domain.RateLimitedError
	if err := f.db.CreateFeedbackMessage(f.ctx, message(user, later)); !errors.As(err, &limited) || limited.RetryAfterSeconds != 23*60*60 {
		t.Fatalf("over the limit = %v, %+v", err, limited)
	}
	if err := f.db.CreateFeedbackMessage(f.ctx, first); err != nil {
		t.Fatalf("retry at the limit = %v", err)
	}
	if err := f.db.CreateFeedbackMessage(f.ctx, message(user, f.now.Add(24*time.Hour+time.Second))); err != nil {
		t.Fatalf("a day later = %v", err)
	}

	list, err := f.db.ListFeedbackMessages(f.ctx, 1, 0)
	if err != nil || len(list) != 1 || list[0].Username != name || list[0].Message != first.Message || list[0].Diagnostics != first.Diagnostics || list[0].AppVersion != "1.4.0" {
		t.Fatalf("list = %d, %v", len(list), err)
	}

	// Deleting the account takes its messages along, and nothing follows.
	if err := f.db.DeleteAccount(f.ctx, domain.DeleteAccountParams{UserID: user, Username: name, Now: f.now}); err != nil {
		t.Fatal(err)
	}
	if count(user) != 0 {
		t.Fatalf("%d messages left after deletion", count(user))
	}
	if err := f.db.CreateFeedbackMessage(f.ctx, message(user, later)); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("after deletion = %v", err)
	}
}

func TestAccountStorageCountsOnlyLiveData(t *testing.T) {
	f := newSignInFixture(t)
	user, other := f.user(uniqueUsername("storage")), f.user(uniqueUsername("other"))
	if used, err := f.db.AccountStorage(f.ctx, user); err != nil || used != (domain.AccountStorage{}) {
		t.Fatalf("empty account = %+v, %v", used, err)
	}
	sessions := map[uuid.UUID][]uuid.UUID{}
	for _, owner := range []uuid.UUID{user, user, other} {
		session, err := f.db.CreateHistorySession(f.ctx, historySessionParams(owner, f.now))
		if err != nil {
			t.Fatal(err)
		}
		sessions[owner] = append(sessions[owner], session.ID)
		for range 2 {
			if _, err := f.db.AppendHistoryTurn(f.ctx, historyTurnParams(session.ID, owner, f.now)); err != nil {
				t.Fatal(err)
			}
		}
		recording := domain.Recording{ID: uuid.New(), UserID: owner, SessionID: session.ID, RecordingID: uuid.New(), KeyVersion: 1, SizeBytes: 1000, DurationMS: 1000, ContentType: "audio/mp4", StartedAt: f.now, CreatedAt: f.now}
		if _, begun, err := f.db.BeginRecording(f.ctx, recording, 1<<30); err != nil || !begun {
			t.Fatalf("recording begun = %v, %v", begun, err)
		}
		if _, stored, err := f.db.CompleteRecording(f.ctx, owner, recording.ID, make([]byte, 32), f.now); err != nil || !stored {
			t.Fatalf("recording stored = %v, %v", stored, err)
		}
	}
	if used, err := f.db.AccountStorage(f.ctx, user); err != nil || used != (domain.AccountStorage{HistorySessions: 2, HistoryTurns: 4, Recordings: 2, RecordingBytes: 2000}) {
		t.Fatalf("two sessions = %+v, %v", used, err)
	}
	if _, err := f.db.ApplyHistoryOperation(f.ctx, domain.HistoryOperationParams{OperationID: uuid.New(), UserID: user, Kind: "session.delete", SessionID: sessions[user][0], Now: f.now}); err != nil {
		t.Fatal(err)
	}
	if used, err := f.db.AccountStorage(f.ctx, user); err != nil || used != (domain.AccountStorage{HistorySessions: 1, HistoryTurns: 2, Recordings: 1, RecordingBytes: 1000}) {
		t.Fatalf("after deleting one = %+v, %v", used, err)
	}
}
