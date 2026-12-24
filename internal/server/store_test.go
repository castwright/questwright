package server

import (
	"context"
	"strings"
	"testing"

	"github.com/castwright/questwright/internal/pgtest"
)

func TestPostgresStore(t *testing.T) {
	t.Setenv("PG_URL", pgtest.NewDB(t, ""))
	for _, want := range []int64{1, 2} { // the second time is a restart
		s, err := openStore(StoreConfig{PostgresURLEnv: "PG_URL"})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := s.Incr(context.Background(), "starts", 1); n != want || err != nil {
			t.Errorf("starts = %d, %v; want %d", n, err, want)
		}
		_ = s.Close()
	}
}

// A server that can't reach its Postgres doesn't start, and says why without
// the password.
func TestPostgresStoreErrors(t *testing.T) {
	t.Setenv("PG_URL", "postgres://u:hunter2@127.0.0.1:1/q")
	t.Setenv("PG_EMPTY", "")
	for env, want := range map[string]string{"PG_URL": "127.0.0.1", "PG_EMPTY": "PG_EMPTY is empty"} {
		_, err := openStore(StoreConfig{PostgresURLEnv: env})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("$%s: %v; want an error with %q and no password", env, err, want)
		}
	}
}
