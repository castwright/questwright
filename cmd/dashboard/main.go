// Command dashboard serves a read-only web view of one world (rankings + the
// active quest) over the shared Redis state store. It is a separate process
// from the game and never writes, so it can run wherever it can reach Redis.
//
// WORLD picks the world to show (default "default"); STATE_PREFIX is the
// store-wide key prefix (default "questwright:").
//
// Deprecated: cmd/questwright serves every world's dashboard at /w/<id>/.
// This standalone reader stays for deployments that run it apart from the game.
package main

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/castwright/questwright/internal/rpgweb"
	"github.com/castwright/questwright/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	addr := envOr("DASHBOARD_ADDR", ":8080")
	redisAddr := envOr("REDIS_ADDR", "redis:6379")
	prefix := envOr("STATE_PREFIX", "questwright:")
	world := envOr("WORLD", store.DefaultWorld)
	if !store.ValidWorld(world) {
		log.Error("invalid WORLD: want 1-32 of [a-z0-9-]", "world", world)
		os.Exit(1)
	}

	base := store.NewRedis(redisAddr, os.Getenv("REDIS_PASSWORD"), prefix)
	defer func() { _ = base.Close() }()

	srv := rpgweb.New(store.Scoped(base, world))
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Info("dashboard listening", "addr", addr, "redis", redisAddr, "world", world)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("dashboard server failed", "err", err)
		os.Exit(1)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
