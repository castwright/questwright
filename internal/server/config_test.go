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

func TestParseSQLiteStore(t *testing.T) {
	cfg, err := Parse([]byte("store: {sqlite_path: \"questwright.db\"}\nworlds:\n  - id: default\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if s := cfg.Store; s.SQLitePath != "questwright.db" || s.Memory || s.Prefix != "" {
		t.Errorf("store = %+v; want only sqlite_path", s)
	}
}

func TestParsePostgresStore(t *testing.T) {
	cfg, err := Parse([]byte("store: {postgres_url_env: QUESTWRIGHT_POSTGRES_URL}\nworlds:\n  - id: default\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if s := cfg.Store; s.PostgresURLEnv != "QUESTWRIGHT_POSTGRES_URL" || s.Memory || s.Prefix != "" {
		t.Errorf("store = %+v; want only postgres_url_env", s)
	}
}

// The likely mistakes put the URL itself in the config. The error is what ends
// up in a log, so it can't repeat it.
func TestPostgresURLInTheConfigIsNotRepeated(t *testing.T) {
	for _, store := range []string{
		`"postgres://u:hunter2@db/q"`,
		`{postgres_url_env: "postgres://u:hunter2@db/q"}`,
		`{postgres_url: "postgres://u:hunter2@db/q"}`,
	} {
		_, err := Parse([]byte("store: " + store + "\nworlds:\n  - id: a\n"))
		if err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "postgres_url") {
			t.Errorf("store: %s: %v; want an error about postgres_url_env, without the password", store, err)
		}
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"page-only on IRC":   {"store: memory\nadapters:\n  - {name: net, type: irc}\nworlds:\n  - id: a\n    channels: [{network: net, channel: \"#a\", page_only: true}]\n", "page_only works on Twitch and YouTube"},
		"page-only on Kick":  {"store: memory\nadapters:\n  - {name: ki, type: kick}\nworlds:\n  - id: a\n    channels: [{network: ki, channel: a, page_only: true}]\n", "page_only works on Twitch and YouTube"},
		"unknown announce":   {"store: memory\nworlds:\n  - id: a\n    announce: loud\n", "loud"},
		"unknown ruleset":    {"store: memory\nworlds:\n  - id: a\n    ruleset: chaos\n", "chaos"},
		"duplicate world":    {"store: memory\nworlds:\n  - id: a\n  - id: a\n", "duplicate world"},
		"bad world id":       {"store: memory\nworlds:\n  - id: Bad_ID\n", "Bad_ID"},
		"no worlds":          {"store: memory\n", "at least one world"},
		"no store":           {"worlds:\n  - id: a\n", "store"},
		"redis without addr": {"store:\n  prefix: x\nworlds:\n  - id: a\n", "redis_addr"},
		"sqlite and redis":   {"store: {sqlite_path: q.db, redis_addr: r:6379}\nworlds:\n  - id: a\n", "redis_addr is a Redis setting"},
		"sqlite and prefix":  {"store: {sqlite_path: q.db, prefix: x}\nworlds:\n  - id: a\n", "prefix is a Redis setting"},
		"postgres and redis": {"store: {postgres_url_env: X, redis_addr: r:6379}\nworlds:\n  - id: a\n", "redis_addr can't be combined with postgres_url_env"},
		"postgres, password": {"store: {postgres_url_env: X, redis_password_env: P}\nworlds:\n  - id: a\n", "redis_password_env can't be combined with postgres_url_env"},
		"postgres, prefix":   {"store: {postgres_url_env: X, prefix: x}\nworlds:\n  - id: a\n", "prefix can't be combined with postgres_url_env"},
		"postgres, sqlite":   {"store: {postgres_url_env: X, sqlite_path: q.db}\nworlds:\n  - id: a\n", "sqlite_path can't be combined with postgres_url_env"},
		"empty store":        {"store: {}\nworlds:\n  - id: a\n", "sqlite_path, redis_addr or postgres_url_env"},
		"sqlite typo":        {"store: {sqlite_file: q.db}\nworlds:\n  - id: a\n", "sqlite_file"},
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

const adapterConfig = `
store: memory
adapters:
  - name: libera
    type: irc
    server: irc.libera.chat:6697
    sasl_password_env: LIBERA_PASS
  - name: twitch-main
    type: twitch
worlds:
  - id: default
    channels:
      - network: libera
        channel: "#idlerpg"
  - id: stream-1
    ruleset: stream
    channels:
      - {network: twitch-main, channel: somestreamer}
      - {network: libera, channel: "#stream-1"}
`

func TestParseAdaptersAndBindings(t *testing.T) {
	cfg, err := Parse([]byte(adapterConfig))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.Adapters) != 2 || cfg.Adapters[0].Name != "libera" || cfg.Adapters[0].Type != "irc" ||
		cfg.Adapters[1].Name != "twitch-main" || cfg.Adapters[1].Type != "twitch" {
		t.Fatalf("adapters = %+v", cfg.Adapters)
	}
	var irc struct {
		Server          string `yaml:"server"`
		SASLPasswordEnv string `yaml:"sasl_password_env"`
	}
	if err := cfg.Adapters[0].Decode(&irc); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if irc.Server != "irc.libera.chat:6697" || irc.SASLPasswordEnv != "LIBERA_PASS" {
		t.Errorf("irc settings = %+v", irc)
	}
	var tight struct {
		Server string `yaml:"server"`
	}
	if err := cfg.Adapters[0].Decode(&tight); err == nil || !strings.Contains(err.Error(), "sasl_password_env") {
		t.Errorf("Decode into a narrower type = %v; want an unknown-field error", err)
	}
	if err := cfg.Adapters[1].Decode(nil); err != nil {
		t.Errorf("Decode(nil) on an adapter with no settings = %v", err)
	}
	if err := cfg.Adapters[0].Decode(nil); err == nil {
		t.Error("Decode(nil) on an adapter with settings should fail: they'd be ignored")
	}
	if got := cfg.Worlds[1].Channels; len(got) != 2 || got[0] != (ChannelBinding{Network: "twitch-main", Channel: "somestreamer"}) {
		t.Errorf("stream-1 channels = %+v", got)
	}
}

func TestParseRejectsBadAdapters(t *testing.T) {
	head := "store: memory\n"
	cases := map[string]struct{ yaml, want string }{
		"adapter without name":    {head + "adapters:\n  - type: irc\nworlds:\n  - id: a\n", "name"},
		"adapter without type":    {head + "adapters:\n  - name: x\nworlds:\n  - id: a\n", "type"},
		"bad adapter name":        {head + "adapters:\n  - {name: Libera Chat, type: irc}\nworlds:\n  - id: a\n", "Libera Chat"},
		"duplicate adapter name":  {head + "adapters:\n  - {name: x, type: irc}\n  - {name: x, type: irc}\nworlds:\n  - id: a\n", "duplicate adapter"},
		"binding to no adapter":   {head + "worlds:\n  - id: a\n    channels:\n      - {network: ghost, channel: \"#a\"}\n", "ghost"},
		"binding without channel": {head + "adapters:\n  - {name: x, type: irc}\nworlds:\n  - id: a\n    channels:\n      - {network: x}\n", "channel"},
		"channel bound twice":     {head + "adapters:\n  - {name: x, type: irc}\nworlds:\n  - id: a\n    channels:\n      - {network: x, channel: \"#a\"}\n  - id: b\n    channels:\n      - {network: x, channel: \"#A\"}\n", "already bound"},
		"adapter not a mapping":   {head + "adapters:\n  - irc\nworlds:\n  - id: a\n", "mapping"},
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

func TestAddAdapter(t *testing.T) {
	cfg, err := Parse([]byte(adapterConfig))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddAdapter(AdapterConfig{Name: "console", Type: "console"}, "default", "#default"); err != nil {
		t.Fatalf("AddAdapter: %v", err)
	}
	if err := cfg.AddAdapter(AdapterConfig{Name: "console", Type: "console"}, "stream-1", "#x"); err == nil {
		t.Error("a second adapter named console should be rejected")
	}
	if err := cfg.AddAdapter(AdapterConfig{Name: "other", Type: "console"}, "nope", "#x"); err == nil {
		t.Error("binding to a missing world should be rejected")
	}
}
