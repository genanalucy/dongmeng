package store

import (
	"os"
	"strings"
	"testing"
)

// TestEncryptedHistoryMigrationStoresOnlyCiphertext pins the 000007 schema
// contract: tombstone-capable owner-scoped tables, composite foreign keys, and
// no plaintext columns.
func TestEncryptedHistoryMigrationStoresOnlyCiphertext(t *testing.T) {
	contents, err := os.ReadFile("../../../migrations/000007_encrypted_history.up.sql")
	if err != nil {
		t.Fatalf("read encrypted history migration: %v", err)
	}
	schema := string(contents)
	required := []string{
		"user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE",
		"CONSTRAINT history_sessions_id_user_unique UNIQUE (id, user_id)",
		"CONSTRAINT history_turns_session_owner_fk FOREIGN KEY (session_id, user_id) REFERENCES history_sessions(id, user_id) ON DELETE CASCADE",
		"CONSTRAINT history_turns_key_version_positive CHECK (key_version >= 1)",
		"octet_length(nonce) = 12",
		"octet_length(ciphertext) BETWEEN 16 AND 262144",
		"deleted_at timestamptz",
		"CREATE INDEX history_sessions_user_live_idx",
		"WHERE deleted_at IS NULL",
		"CREATE INDEX history_turns_session_created_idx",
		"CREATE INDEX history_turns_user_live_idx",
	}
	for _, fragment := range required {
		if !strings.Contains(schema, fragment) {
			t.Errorf("encrypted history migration missing %q", fragment)
		}
	}
	for _, forbidden := range []string{"title text", "content text", "body text", "summary text", "text NOT NULL"} {
		if strings.Contains(schema, forbidden) {
			t.Errorf("encrypted history migration must not define plaintext storage: %q", forbidden)
		}
	}
	if count := strings.Count(schema, " timestamp "); count != 0 {
		t.Errorf("encrypted history migration contains %d timezone-naive timestamp columns", count)
	}
}

// TestEncryptedHistoryDownMigrationDropsBothTablesInOrder ensures the paired
// down migration reverses the schema without touching unrelated tables.
func TestEncryptedHistoryDownMigrationDropsBothTablesInOrder(t *testing.T) {
	contents, err := os.ReadFile("../../../migrations/000007_encrypted_history.down.sql")
	if err != nil {
		t.Fatalf("read encrypted history down migration: %v", err)
	}
	schema := string(contents)
	turns := strings.Index(schema, "DROP TABLE IF EXISTS history_turns;")
	sessions := strings.Index(schema, "DROP TABLE IF EXISTS history_sessions;")
	if turns == -1 || sessions == -1 || turns > sessions {
		t.Fatalf("down migration must drop history_turns before history_sessions:\n%s", schema)
	}
	for _, forbidden := range []string{"DROP TABLE users", "DROP TABLE translation_sessions", "DELETE FROM", "UPDATE "} {
		if strings.Contains(schema, forbidden) {
			t.Errorf("down migration must not touch unrelated data: %q", forbidden)
		}
	}
}

// TestHistoryProjectsMigrationStoresOnlyCiphertext pins 000020: projects are
// sealed documents with no plaintext columns, sessions reference a project of
// the same owner, and project changes share the cursor stream.
func TestHistoryProjectsMigrationStoresOnlyCiphertext(t *testing.T) {
	contents, err := os.ReadFile("../../../migrations/000020_history_projects.up.sql")
	if err != nil {
		t.Fatalf("read history projects migration: %v", err)
	}
	schema := string(contents)
	for _, fragment := range []string{
		"user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE",
		"CONSTRAINT history_projects_id_user_unique UNIQUE (id, user_id)",
		"octet_length(nonce) = 12 AND octet_length(ciphertext) BETWEEN 16 AND 262144",
		"FOREIGN KEY (project_id, user_id) REFERENCES history_projects(id, user_id)",
		"ALTER COLUMN session_id DROP NOT NULL",
		"'project.upsert', 'project.delete', 'session.project'",
		"CHECK (session_id IS NOT NULL OR project_id IS NOT NULL)",
	} {
		if !strings.Contains(schema, fragment) {
			t.Errorf("history projects migration missing %q", fragment)
		}
	}
	for _, forbidden := range []string{"name text", "color text", "title text", "text NOT NULL", " timestamp "} {
		if strings.Contains(schema, forbidden) {
			t.Errorf("history projects migration must not define %q", forbidden)
		}
	}
	down, err := os.ReadFile("../../../migrations/000020_history_projects.down.sql")
	if err != nil {
		t.Fatalf("read history projects down migration: %v", err)
	}
	operations := strings.Index(string(down), "DELETE FROM history_operations")
	changes := strings.Index(string(down), "DELETE FROM history_changes")
	if operations == -1 || changes == -1 || operations > changes {
		t.Fatal("down migration must drop project idempotency records before their changes")
	}
}

// TestHistoryRecordingsMigrationKeepsFilesAccountedFor pins 000021: rows are
// never cascaded away from their files, sessions the server has not seen are
// allowed, and tombstones stay in the uniqueness rule.
func TestHistoryRecordingsMigrationKeepsFilesAccountedFor(t *testing.T) {
	contents, err := os.ReadFile("../../../migrations/000021_history_recordings.up.sql")
	if err != nil {
		t.Fatalf("read history recordings migration: %v", err)
	}
	schema := string(contents)
	for _, fragment := range []string{
		"user_id uuid NOT NULL REFERENCES users(id),",
		"session_id uuid NOT NULL,",
		"CHECK (content_type = 'audio/mp4')",
		"ON history_recordings (user_id, session_id, recording_id)\n    WHERE stored_at IS NOT NULL;",
	} {
		if !strings.Contains(strings.ReplaceAll(schema, "\r\n", "\n"), fragment) {
			t.Errorf("history recordings migration missing %q", fragment)
		}
	}
	for _, forbidden := range []string{"REFERENCES users(id) ON DELETE", "REFERENCES history_sessions", " timestamp "} {
		if strings.Contains(schema, forbidden) {
			t.Errorf("history recordings migration must not define %q", forbidden)
		}
	}
	down, err := os.ReadFile("../../../migrations/000021_history_recordings.down.sql")
	if err != nil {
		t.Fatalf("read history recordings down migration: %v", err)
	}
	if !strings.Contains(string(down), "DROP TABLE IF EXISTS history_recordings;") {
		t.Error("history recordings down migration must drop its table")
	}
}
