//go:build integration

package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestHistoryPushBatch covers a push as one transaction: what is kept when an
// operation is refused, the caps inside one push, and the change log that no
// longer keeps what a deletion made pointless.
func TestHistoryPushBatch(t *testing.T) {
	dsn := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: dsn, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply history batch test migrations")
	}
	db, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal("open isolated history batch test database")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("open history batch fixture pool")
	}
	t.Cleanup(raw.Close)
	users := []uuid.UUID{}
	t.Cleanup(func() {
		cleanupContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := raw.Exec(cleanupContext, `DELETE FROM users WHERE id = ANY($1)`, users); err != nil {
			t.Error("cleanup history batch fixture users")
		}
	})
	user := func(t *testing.T, name string) uuid.UUID {
		id := insertHistoryUser(t, ctx, raw, name)
		users = append(users, id)
		return id
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	turn := func(owner, session uuid.UUID) domain.HistoryOperationParams {
		return domain.HistoryOperationParams{OperationID: uuid.New(), UserID: owner, Kind: domain.HistoryTurnUpsert, SessionID: session, TurnID: ptr(uuid.New()), KeyVersion: 1, Nonce: make([]byte, 12), Ciphertext: make([]byte, 40), Now: now}
	}
	remove := func(owner, session uuid.UUID) domain.HistoryOperationParams {
		return domain.HistoryOperationParams{OperationID: uuid.New(), UserID: owner, Kind: domain.HistorySessionDelete, SessionID: session, Now: now}
	}
	count := func(t *testing.T, query string, args ...any) (n int) {
		t.Helper()
		if err := raw.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	liveTurns := func(t *testing.T, owner uuid.UUID) int {
		return count(t, `SELECT count(*) FROM history_turns WHERE user_id=$1 AND deleted_at IS NULL`, owner)
	}
	fill := func(t *testing.T, owner uuid.UUID, turns int) uuid.UUID {
		t.Helper()
		session := uuid.New()
		if _, err := raw.Exec(ctx, `INSERT INTO history_sessions(id,user_id,created_at) VALUES($1,$2,$3)`, session, owner, now); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(ctx, `INSERT INTO history_turns(user_id,session_id,key_version,nonce,ciphertext,created_at) SELECT $1,$2,1,decode(repeat('00',12),'hex'),decode(repeat('00',40),'hex'),$3 FROM generate_series(1,$4::int)`, owner, session, now, turns); err != nil {
			t.Fatal(err)
		}
		return session
	}

	t.Run("a refusal keeps what came before it", func(t *testing.T) {
		owner, other := user(t, "batch-owner"), user(t, "batch-other")
		foreign := uuid.New()
		if _, err := db.ApplyHistoryOperation(ctx, turn(other, foreign)); err != nil {
			t.Fatal(err)
		}
		first, second := turn(owner, uuid.New()), turn(owner, uuid.New())
		push := []domain.HistoryOperationParams{first, second, turn(owner, foreign), turn(owner, uuid.New())}
		cursors, err := db.ApplyHistoryOperations(ctx, push)
		if !errors.Is(err, domain.ErrNotFound) || len(cursors) != 2 || cursors[0] >= cursors[1] {
			t.Fatalf("cursors = %v, %v", cursors, err)
		}
		if n := liveTurns(t, owner); n != 2 {
			t.Fatalf("live turns = %d", n)
		}
		again, err := db.ApplyHistoryOperations(ctx, push[:2])
		if err != nil || len(again) != 2 || again[0] != cursors[0] || again[1] != cursors[1] {
			t.Fatalf("repeated push = %v, %v; want %v", again, err, cursors)
		}
		// One push never writes for two users.
		if cursors, err := db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{turn(owner, uuid.New()), turn(other, foreign)}); !errors.Is(err, domain.ErrInvalid) || len(cursors) != 1 {
			t.Fatalf("mixed users = %v, %v", cursors, err)
		}
	})

	// Face to face the way of pressing may change in the middle. The app keeps
	// the session, so everything lands in one conversation; a sentence that is
	// sent again, also as a new operation, is still one sentence.
	t.Run("a conversation goes on under the same session", func(t *testing.T) {
		owner := user(t, "batch-one-conversation")
		session := uuid.New()
		before, during, after := turn(owner, session), turn(owner, session), turn(owner, session)
		again := during
		again.OperationID = uuid.New()
		for _, push := range [][]domain.HistoryOperationParams{{before, during}, {again, after}, {during, after}} {
			if _, err := db.ApplyHistoryOperations(ctx, push); err != nil {
				t.Fatal(err)
			}
		}
		if n := liveTurns(t, owner); n != 3 {
			t.Fatalf("%d sentences, want 3", n)
		}
		if n := count(t, `SELECT count(*) FROM history_sessions WHERE user_id=$1`, owner); n != 1 {
			t.Fatalf("%d conversations, want 1", n)
		}
	})

	t.Run("the caps hold inside one push", func(t *testing.T) {
		owner := user(t, "batch-turn-cap")
		full := fill(t, owner, domain.HistoryMaxLiveTurns-2)
		fresh := uuid.New()
		cursors, err := db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{turn(owner, full), turn(owner, full), turn(owner, fresh)})
		if !errors.Is(err, domain.ErrHistoryLimitExceeded) || len(cursors) != 2 || liveTurns(t, owner) != domain.HistoryMaxLiveTurns {
			t.Fatalf("turn cap = %v, %v, live %d", cursors, err, liveTurns(t, owner))
		}
		// The refused turn must not leave its empty session behind.
		if n := count(t, `SELECT count(*) FROM history_sessions WHERE id=$1`, fresh); n != 0 {
			t.Fatal("a refused turn created a session")
		}
		// Deleting makes room for the operations after it in the same push.
		cursors, err = db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{remove(owner, full), turn(owner, fresh)})
		if err != nil || len(cursors) != 2 || liveTurns(t, owner) != 1 {
			t.Fatalf("push after delete = %v, %v, live %d", cursors, err, liveTurns(t, owner))
		}

		capped := user(t, "batch-session-cap")
		if _, err := raw.Exec(ctx, `INSERT INTO history_sessions(user_id,created_at) SELECT $1,$2 FROM generate_series(1,$3::int)`, capped, now, domain.HistoryMaxLiveSessions-1); err != nil {
			t.Fatal(err)
		}
		last := uuid.New()
		cursors, err = db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{turn(capped, last), turn(capped, last), turn(capped, uuid.New())})
		if !errors.Is(err, domain.ErrHistoryLimitExceeded) || len(cursors) != 2 {
			t.Fatalf("session cap = %v, %v", cursors, err)
		}
	})

	t.Run("a deletion replaces the session's older changes", func(t *testing.T) {
		owner := user(t, "batch-compaction")
		kept, gone, alsoGone := uuid.New(), uuid.New(), uuid.New()
		repeated := turn(owner, gone)
		cursors, err := db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{
			turn(owner, kept), repeated, turn(owner, gone),
			{OperationID: uuid.New(), UserID: owner, Kind: domain.HistoryTitlePatch, SessionID: gone, KeyVersion: 1, TitleNonce: make([]byte, 12), TitleCiphertext: make([]byte, 40), Now: now},
			turn(owner, alsoGone),
		})
		if err != nil {
			t.Fatal(err)
		}
		deletes, err := db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{remove(owner, gone), turn(owner, kept), remove(owner, alsoGone)})
		if err != nil {
			t.Fatal(err)
		}
		changes, err := db.ListHistoryChanges(ctx, owner, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		got := []int64{}
		for _, change := range changes {
			got = append(got, change.Cursor)
		}
		want := []int64{cursors[0], deletes[0], deletes[1], deletes[2]}
		if len(got) != len(want) {
			t.Fatalf("changes = %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("changes = %v, want %v", got, want)
			}
		}
		// A device that stopped in the middle of the removed ones carries on.
		if rest, err := db.ListHistoryChanges(ctx, owner, cursors[2], 100); err != nil || len(rest) != 3 || rest[0].Cursor != deletes[0] {
			t.Fatalf("changes after a removed cursor = %+v, %v", rest, err)
		}
		// The same operation still gets its answer; a new one stays refused.
		if cursor, err := db.ApplyHistoryOperation(ctx, repeated); err != nil || cursor != cursors[1] {
			t.Fatalf("repeated operation = %d, %v; want %d", cursor, err, cursors[1])
		}
		if _, err := db.ApplyHistoryOperation(ctx, turn(owner, gone)); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("turn into a deleted session = %v", err)
		}
	})

	t.Run("two devices pushing at once never pass the cap", func(t *testing.T) {
		owner := user(t, "batch-concurrent")
		full := fill(t, owner, domain.HistoryMaxLiveTurns-30)
		results := make(chan int, 4)
		for range 4 {
			go func() {
				push := []domain.HistoryOperationParams{}
				for range 20 {
					push = append(push, turn(owner, full))
				}
				cursors, err := db.ApplyHistoryOperations(ctx, push)
				if err != nil && !errors.Is(err, domain.ErrHistoryLimitExceeded) {
					t.Error(err)
				}
				results <- len(cursors)
			}()
		}
		total := 0
		for range 4 {
			total += <-results
		}
		if total != 30 || liveTurns(t, owner) != domain.HistoryMaxLiveTurns {
			t.Fatalf("accepted %d, live %d", total, liveTurns(t, owner))
		}
	})

	// A device asks for what comes after the last cursor it saw. If a push that
	// took a lower cursor could commit after one with a higher cursor, the
	// device would never hear of it.
	t.Run("a device pulling while others push misses nothing", func(t *testing.T) {
		owner := user(t, "batch-pulling")
		const devices, pushes, size = 4, 25, 3
		done := make(chan struct{})
		go func() {
			defer close(done)
			var pushing sync.WaitGroup
			for range devices {
				// Each device has its own conversation: sharing one would make
				// them wait for its row and hide a missing per-account lock.
				session := uuid.New()
				pushing.Add(1)
				go func() {
					defer pushing.Done()
					for range pushes {
						if _, err := db.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{turn(owner, session), turn(owner, session), turn(owner, session)}); err != nil {
							t.Error(err)
							return
						}
					}
				}()
			}
			pushing.Wait()
		}()
		var after int64
		pulled := 0
		for finished := false; ; {
			changes, err := db.ListHistoryChanges(ctx, owner, after, 100)
			if err != nil {
				t.Fatal(err)
			}
			if len(changes) > 0 {
				pulled += len(changes)
				after = changes[len(changes)-1].Cursor
				continue
			}
			if finished {
				break
			}
			select {
			case <-done:
				finished = true
			default:
			}
		}
		if want := devices * pushes * size; liveTurns(t, owner) != want || pulled != want {
			t.Fatalf("pulled %d of %d stored sentences, want %d", pulled, liveTurns(t, owner), want)
		}
	})

	t.Run("the migration goes back and forth with compacted data", func(t *testing.T) {
		run := func(name string) {
			t.Helper()
			sql, err := os.ReadFile(filepath.Join(repositoryMigrationDirectory(t), "000028_history_change_compaction."+name+".sql"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(ctx, string(sql)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		operations := count(t, `SELECT count(*) FROM history_operations`)
		orphans := count(t, `SELECT count(*) FROM history_operations o WHERE NOT EXISTS (SELECT 1 FROM history_changes c WHERE c.cursor=o.cursor)`)
		if orphans == 0 {
			t.Fatal("nothing was compacted")
		}
		run("down")
		if n := count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('history_operations_cursor_fkey','history_operations_id_user_unique','history_turns_id_user_unique')`); n != 3 {
			t.Fatalf("constraints after down = %d", n)
		}
		// The previous version writes a change and its operation this way.
		owner := user(t, "batch-old-version")
		var cursor int64
		if err := raw.QueryRow(ctx, `INSERT INTO history_changes(user_id,session_id,action) VALUES($1,$2,'turn.upsert') RETURNING cursor`, owner, uuid.New()).Scan(&cursor); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(ctx, `INSERT INTO history_operations(operation_id,user_id,cursor) VALUES($1,$2,$3)`, uuid.New(), owner, cursor); err != nil {
			t.Fatal(err)
		}
		if n := count(t, `SELECT count(*) FROM history_operations`); n != operations+1 {
			t.Fatalf("operations after down = %d, want %d", n, operations+1)
		}
		run("up")
		run("up")
		if n := count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('history_operations_cursor_fkey','history_operations_id_user_unique','history_turns_id_user_unique')`); n != 0 {
			t.Fatalf("constraints after up = %d", n)
		}
	})
}
