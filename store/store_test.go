package store_test

import (
	"os"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/castwright/questwright/internal/storetest"
	"github.com/castwright/questwright/store"
)

func TestMemStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMem() })
}

func openRedis(t *testing.T) store.Store {
	// miniredis is a rewrite of Redis. Point this at a real, disposable one to
	// check the two agree: every test key goes under the prefix below.
	addr := os.Getenv("QUESTWRIGHT_TEST_REDIS")
	if addr == "" {
		addr = miniredis.RunT(t).Addr()
	}
	s := store.NewRedis(addr, "", "test:"+t.Name()+":")
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestRedisStore(t *testing.T) {
	storetest.Run(t, openRedis)
	var skip []string
	if os.Getenv("QUESTWRIGHT_TEST_REDIS") == "" {
		skip = append(skip, "HashOverflowIsAnError") // miniredis wraps around; Redis doesn't
	}
	storetest.RunShared(t, openRedis, skip...)
}
