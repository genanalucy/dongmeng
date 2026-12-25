package store

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// statementTx records statements; the integration tests run them for real.
type statementTx struct {
	pgx.Tx
	statements []string
}

func (t *statementTx) Exec(_ context.Context, statement string, _ ...any) (pgconn.CommandTag, error) {
	t.statements = append(t.statements, statement)
	return pgconn.CommandTag{}, nil
}

type accountRow struct {
	enabled bool
	err     error
}

func (r accountRow) Scan(out ...any) error {
	if r.err == nil {
		*out[0].(*bool) = r.enabled
	}
	return r.err
}

type accountTx struct {
	pgx.Tx
	row accountRow
}

func (t accountTx) QueryRow(context.Context, string, ...any) pgx.Row { return t.row }

func TestHistoryWritesNeedAnOpenAccount(t *testing.T) {
	for name, test := range map[string]struct {
		row  accountRow
		want error
	}{
		"open":     {accountRow{enabled: true}, nil},
		"disabled": {accountRow{}, domain.ErrUnauthorized},
		"missing":  {accountRow{err: pgx.ErrNoRows}, domain.ErrNotFound},
	} {
		if err := accountOpen(context.Background(), accountTx{row: test.row}, uuid.New()); !errors.Is(err, test.want) {
			t.Errorf("%s account = %v, want %v", name, err, test.want)
		}
	}
}

// TestAccountDeletionClearsEverySealedHistoryColumn derives the sealed columns
// from the migrations, so a table that gains one cannot be forgotten here.
func TestAccountDeletionClearsEverySealedHistoryColumn(t *testing.T) {
	entries, err := os.ReadDir("../../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`^(?:CREATE|ALTER) TABLE (history_\w+)`)
	column := regexp.MustCompile(`^\s+(?:ADD COLUMN )?(\w*ciphertext|content_mac) bytea`)
	sealed := map[string]string{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".up.sql") {
			continue
		}
		contents, err := os.ReadFile("../../../migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		current := ""
		for _, line := range strings.Split(string(contents), "\n") {
			if match := table.FindStringSubmatch(line); match != nil {
				current = match[1]
			} else if match := column.FindStringSubmatch(line); match != nil && current != "" {
				sealed[current] = match[1]
			}
		}
	}
	if len(sealed) != 4 {
		t.Fatalf("sealed history columns = %v", sealed)
	}

	recorded := &statementTx{}
	if err := clearAccountHistory(context.Background(), recorded, uuid.New(), time.Now()); err != nil {
		t.Fatal(err)
	}
	for name, field := range sealed {
		cleared := regexp.MustCompile(`^UPDATE ` + name + ` SET .*\b` + field + `=NULL.*deleted_at=.*WHERE user_id=\$1`)
		found := false
		for _, statement := range recorded.statements {
			found = found || cleared.MatchString(statement)
		}
		if !found {
			t.Errorf("account deletion keeps %s.%s", name, field)
		}
	}
}
