//go:build integration

package integration_test

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestHistoryProjectsPersistence covers the 000020 project operations against
// isolated PostgreSQL: sealed documents, session moves, tombstones that clear
// assignments, stale offline operations accepted as no-ops, and owner scoping.
func TestHistoryProjectsPersistence(t *testing.T) {
	dsn := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: dsn, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply history project test migrations")
	}
	db, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal("open isolated history project test database")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("open history project fixture pool")
	}
	t.Cleanup(raw.Close)
	ownerID, otherID := insertHistoryUser(t, ctx, raw, "history-project-owner"), insertHistoryUser(t, ctx, raw, "history-project-other")
	t.Cleanup(func() {
		cleanupContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := raw.Exec(cleanupContext, `DELETE FROM users WHERE id = ANY($1)`, []uuid.UUID{ownerID, otherID}); err != nil {
			t.Error("cleanup history project fixture users")
		}
	})
	rootKey := make([]byte, historycrypto.MinRootKeyBytes)
	if _, err := rand.Read(rootKey); err != nil {
		t.Fatal("generate history root key")
	}
	cipher, err := historycrypto.NewCipher(rootKey, 1)
	if err != nil {
		t.Fatalf("construct history cipher: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	apply := func(x domain.HistoryOperationParams) (int64, error) {
		x.OperationID, x.Now = uuid.New(), now
		return db.ApplyHistoryOperation(ctx, x)
	}
	sealed := func(user, id uuid.UUID) ([]byte, []byte) {
		nonce, ciphertext, err := cipher.SealTurn(user, id, uuid.New(), []byte(`{"name":"project"}`))
		if err != nil {
			t.Fatalf("seal fixture: %v", err)
		}
		return nonce, ciphertext
	}

	historySession := func(user, id uuid.UUID) (domain.HistorySession, error) {
		values, err := db.HistorySessionsIncludingDeleted(ctx, user, []uuid.UUID{id, id, uuid.New()})
		if err == nil && len(values) != 1 {
			err = domain.ErrNotFound
		}
		return values[id], err
	}
	historyProject := func(user, id uuid.UUID) (domain.HistoryProject, error) {
		values, err := db.HistoryProjectsIncludingDeleted(ctx, user, []uuid.UUID{id})
		if err == nil && len(values) != 1 {
			err = domain.ErrNotFound
		}
		return values[id], err
	}

	sessionID, turnID, projectID := uuid.New(), uuid.New(), uuid.New()
	turnNonce, turnCiphertext := sealed(ownerID, sessionID)
	if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistoryTurnUpsert, SessionID: sessionID, TurnID: &turnID, KeyVersion: 1, Nonce: turnNonce, Ciphertext: turnCiphertext}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	nonce, ciphertext := sealed(ownerID, projectID)
	if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistoryProjectUpsert, ProjectID: &projectID, KeyVersion: 1, Nonce: nonce, Ciphertext: ciphertext}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	moveCursor, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistorySessionMove, SessionID: sessionID, ProjectID: &projectID})
	if err != nil {
		t.Fatalf("move session: %v", err)
	}
	session, err := historySession(ownerID, sessionID)
	if err != nil || session.ProjectID == nil || *session.ProjectID != projectID {
		t.Fatalf("session after move = %+v, %v", session, err)
	}

	if turns, err := db.HistoryTurnsIncludingDeleted(ctx, ownerID, []uuid.UUID{turnID, uuid.New()}); err != nil || len(turns) != 1 || turns[turnID].SessionID != sessionID {
		t.Fatalf("turns by id = %+v, %v", turns, err)
	}
	if turns, err := db.HistoryTurnsIncludingDeleted(ctx, otherID, []uuid.UUID{turnID}); err != nil || len(turns) != 0 {
		t.Fatalf("foreign turns by id = %+v, %v", turns, err)
	}

	t.Run("projects are owner scoped", func(t *testing.T) {
		if _, err := historyProject(otherID, projectID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign read error = %v", err)
		}
		if _, err := apply(domain.HistoryOperationParams{UserID: otherID, Kind: domain.HistoryProjectDelete, ProjectID: &projectID}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("foreign delete error = %v", err)
		}
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistorySessionMove, SessionID: sessionID, ProjectID: ptr(uuid.New())}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("move into unknown project error = %v", err)
		}
	})

	t.Run("changes carry the project", func(t *testing.T) {
		changes, err := db.ListHistoryChanges(ctx, ownerID, 0, 100)
		if err != nil || len(changes) != 3 {
			t.Fatalf("changes = %+v, %v", changes, err)
		}
		if changes[1].SessionID != uuid.Nil || changes[1].ProjectID == nil || *changes[1].ProjectID != projectID {
			t.Fatalf("project change = %+v", changes[1])
		}
		if changes[2].Cursor != moveCursor || changes[2].SessionID != sessionID || changes[2].ProjectID == nil {
			t.Fatalf("move change = %+v", changes[2])
		}
	})

	t.Run("delete tombstones the project and clears assignments", func(t *testing.T) {
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistoryProjectDelete, ProjectID: &projectID}); err != nil {
			t.Fatalf("delete project: %v", err)
		}
		project, err := historyProject(ownerID, projectID)
		if err != nil || project.Live() || project.DeletedAt == nil || project.Nonce != nil || project.Ciphertext != nil {
			t.Fatalf("project after delete = %+v, %v", project, err)
		}
		session, err := historySession(ownerID, sessionID)
		if err != nil || session.ProjectID != nil || session.DeletedAt != nil {
			t.Fatalf("session after project delete = %+v, %v", session, err)
		}
	})

	t.Run("stale offline operations are accepted without resurrecting", func(t *testing.T) {
		nonce, ciphertext := sealed(ownerID, projectID)
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistoryProjectUpsert, ProjectID: &projectID, KeyVersion: 1, Nonce: nonce, Ciphertext: ciphertext}); err != nil {
			t.Fatalf("stale upsert: %v", err)
		}
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistorySessionMove, SessionID: sessionID, ProjectID: &projectID}); err != nil {
			t.Fatalf("stale move: %v", err)
		}
		project, _ := historyProject(ownerID, projectID)
		session, _ := historySession(ownerID, sessionID)
		if project.Live() || session.ProjectID != nil {
			t.Fatalf("tombstone was resurrected: project=%+v session=%+v", project, session)
		}
		// Moving a deleted session is a no-op even into a project the server has
		// never seen; the pull handler copes with the unknown id.
		gone, unknown := uuid.New(), uuid.New()
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistorySessionDelete, SessionID: gone}); err != nil {
			t.Fatalf("delete of never-synced session: %v", err)
		}
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistorySessionMove, SessionID: gone, ProjectID: &unknown}); err != nil {
			t.Fatalf("move of a deleted session into an unknown project: %v", err)
		}
		ghost := uuid.New()
		if _, err := apply(domain.HistoryOperationParams{UserID: ownerID, Kind: domain.HistoryProjectDelete, ProjectID: &ghost}); err != nil {
			t.Fatalf("delete of never-synced project: %v", err)
		}
	})
}

func ptr(value uuid.UUID) *uuid.UUID { return &value }
