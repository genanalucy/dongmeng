package store

import (
	"context"
	"testing"
)

func TestOpenLimitsHowLongAStatementMayRun(t *testing.T) {
	const url = "postgres://cloud:test@127.0.0.1:1/cloud?sslmode=disable"
	for address, want := range map[string]string{url: defaultStatementTimeout, url + "&statement_timeout=500": "500"} {
		db, err := Open(context.Background(), address)
		if err != nil {
			t.Fatal(err)
		}
		if got := db.pool.Config().ConnConfig.RuntimeParams["statement_timeout"]; got != want {
			t.Errorf("statement_timeout = %q, want %q", got, want)
		}
		db.Close()
	}
}
