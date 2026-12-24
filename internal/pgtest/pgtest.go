// Package pgtest gives tests databases of their own on a real Postgres.
package pgtest

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Env names the server to test on: the URL of a role that can create databases.
const Env = "QUESTWRIGHT_TEST_POSTGRES"

// NewDB returns the URL of an empty database that's dropped when t ends. It
// skips t if Env isn't set. options go on the end of CREATE DATABASE.
func NewDB(t testing.TB, options string) string {
	t.Helper()
	server := os.Getenv(Env)
	if server == "" {
		t.Skipf("set %s to the URL of a disposable Postgres to run this", Env)
	}
	u, err := url.Parse(server)
	if err != nil {
		t.Fatalf("%s isn't a URL", Env)
	}
	name := "qwtest_" + strings.ToLower(rand.Text())
	Exec(t, server, "CREATE DATABASE "+name+" "+options)
	t.Cleanup(func() { Exec(t, server, "DROP DATABASE "+name+" WITH (FORCE)") })
	u.Path = "/" + name
	return u.String()
}

// Exec runs one statement on the database at url.
func Exec(t testing.TB, url, stmt string, args ...any) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
}
