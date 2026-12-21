package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

const validConfig = `
store:
  redis_addr: "redis:6379"
  redis_password_env: "REDIS_PASSWORD"
  prefix: "qw:"
worlds:
  - id: default
    ruleset: classic
    interval: 60s
    base_ttl: 5m
    quest_interval: 6h
    quest_duration: 1h
  - id: stream-1
    ruleset: stream
    interval: 10s
presence:
  chat_activity_window: 15m
http:
  addr: ":9090"
`

func TestParseValidConfig(t *testing.T) {
	cfg, err := Parse([]byte(validConfig))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Store.Memory || cfg.Store.RedisAddr != "redis:6379" || cfg.Store.RedisPasswordEnv != "REDIS_PASSWORD" || cfg.Store.Prefix != "qw:" {
		t.Errorf("store = %+v", cfg.Store)
	}
	if len(cfg.Worlds) != 2 {
		t.Fatalf("worlds = %+v; want 2", cfg.Worlds)
	}
	w := cfg.Worlds[0]
	if w.ID != "default" || w.Ruleset != "classic" || w.Interval.D() != time.Minute || w.BaseTTL.D() != 5*time.Minute ||
		w.QuestInterval.D() != 6*time.Hour || w.QuestDuration.D() != time.Hour {
		t.Errorf("world 0 = %+v", w)
	}
	if cfg.Worlds[1].Ruleset != "stream" || cfg.Worlds[1].Interval.D() != 10*time.Second {
		t.Errorf("world 1 = %+v", cfg.Worlds[1])
	}
	if cfg.Presence.ChatActivityWindow.D() != 15*time.Minute {
		t.Errorf("presence = %+v", cfg.Presence)
	}
	if cfg.HTTP.Addr != ":9090" {
		t.Errorf("http = %+v", cfg.HTTP)
	}
}

func TestParseMemoryStoreAndDefaults(t *testing.T) {
	cfg, err := Parse([]byte("store: memory\nworlds:\n  - id: default\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.Store.Memory {
		t.Errorf("store = %+v; want memory", cfg.Store)
	}
	if cfg.Worlds[0].Ruleset != "classic" {
		t.Errorf("ruleset default = %q; want classic", cfg.Worlds[0].Ruleset)
	}
	if cfg.Presence.ChatActivityWindow.D() != 10*time.Minute {
		t.Errorf("window default = %v; want 10m", cfg.Presence.ChatActivityWindow.D())
	}
	if cfg.HTTP.Addr != ":8080" {
		t.Errorf("addr default = %q; want :8080", cfg.HTTP.Addr)
	}
}

func TestParseRedisPrefixDefault(t *testing.T) {
	cfg, err := Parse([]byte("store:\n  redis_addr: \"r:6379\"\nworlds:\n  - id: default\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Store.Prefix != "questwright:" {
		t.Errorf("prefix default = %q; want questwright:", cfg.Store.Prefix)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"unknown ruleset":    {"store: memory\nworlds:\n  - id: a\n    ruleset: chaos\n", "chaos"},
		"duplicate world":    {"store: memory\nworlds:\n  - id: a\n  - id: a\n", "duplicate world"},
		"bad world id":       {"store: memory\nworlds:\n  - id: Bad_ID\n", "Bad_ID"},
		"no worlds":          {"store: memory\n", "at least one world"},
		"no store":           {"worlds:\n  - id: a\n", "store"},
		"redis without addr": {"store:\n  prefix: x\nworlds:\n  - id: a\n", "redis_addr"},
		"bad store scalar":   {"store: postgres\nworlds:\n  - id: a\n", "postgres"},
		"bad duration":       {"store: memory\nworlds:\n  - id: a\n    interval: soon\n", "soon"},
		"negative duration":  {"store: memory\nworlds:\n  - id: a\n    interval: -5s\n", "interval"},
		"unknown field":      {"store: memory\nworlds:\n  - id: a\n    colour: red\n", "colour"},
		"secret inline":      {"store:\n  redis_addr: r:6379\n  redis_password: hunter2\nworlds:\n  - id: a\n", "redis_password"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.yaml))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse error = %v; want it to mention %q", err, c.want)
			}
		})
	}
}

func TestExampleConfigParses(t *testing.T) {
	data, err := os.ReadFile("../../configs/questwright.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(data); err != nil {
		t.Fatalf("example config: %v", err)
	}
}
