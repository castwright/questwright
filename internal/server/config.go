// Package server runs questwright: one game per configured world, the
// per-world dashboards, and the presence sources that feed them. Platform
// adapters (Phase 2) deliver chat into it; until then the console adapter does.
package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/store"
)

// Config is questwright.yaml. Secrets never live in it: *_env fields name the
// environment variable that holds one.
type Config struct {
	Store    StoreConfig    `yaml:"store"`
	Worlds   []WorldConfig  `yaml:"worlds"`
	Presence PresenceConfig `yaml:"presence"`
	HTTP     HTTPConfig     `yaml:"http"`
}

// StoreConfig is either the scalar `memory` or a Redis mapping.
type StoreConfig struct {
	Memory           bool   `yaml:"-"`
	RedisAddr        string `yaml:"redis_addr"`
	RedisPasswordEnv string `yaml:"redis_password_env"`
	Prefix           string `yaml:"prefix"`

	set bool
}

// UnmarshalYAML accepts `store: memory` or a mapping of Redis settings.
func (s *StoreConfig) UnmarshalYAML(n *yaml.Node) error {
	s.set = true
	if n.Kind == yaml.ScalarNode {
		if n.Value != "memory" {
			return fmt.Errorf("line %d: store %q: want `memory` or a redis mapping", n.Line, n.Value)
		}
		s.Memory = true
		return nil
	}
	type plain StoreConfig
	var p plain
	if err := decodeStrict(n, &p); err != nil {
		return err
	}
	*s = StoreConfig(p)
	s.set = true
	return nil
}

// WorldConfig is one world: its ID, its rules and its pace. Zero durations
// take the game's defaults.
type WorldConfig struct {
	ID            string   `yaml:"id"`
	Ruleset       string   `yaml:"ruleset"`
	Interval      Duration `yaml:"interval"`
	BaseTTL       Duration `yaml:"base_ttl"`
	QuestInterval Duration `yaml:"quest_interval"`
	QuestDuration Duration `yaml:"quest_duration"`
}

// PresenceConfig tunes the chat-activity presence source.
type PresenceConfig struct {
	ChatActivityWindow Duration `yaml:"chat_activity_window"`
}

// HTTPConfig is where the dashboards and /healthz listen.
type HTTPConfig struct {
	Addr string `yaml:"addr"`
}

// Duration is a time.Duration written as "60s" or "5m".
type Duration time.Duration

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: duration %q: want e.g. 60s or 5m", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

const (
	defaultPrefix = "questwright:"
	defaultWindow = 10 * time.Minute
	defaultAddr   = ":8080"
)

// Load reads and validates a config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes and validates a config, filling in defaults. Unknown fields
// are errors, so a typo (or a secret pasted inline) doesn't pass silently.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) { // empty file: validate says what's missing
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func decodeStrict(n *yaml.Node, v any) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	if err := enc.Encode(n); err != nil {
		return err
	}
	dec := yaml.NewDecoder(&buf)
	dec.KnownFields(true)
	return dec.Decode(v)
}

func (c *Config) validate() error {
	switch {
	case !c.Store.set && !c.Store.Memory:
		return errors.New("store: required (`memory` or a redis mapping)")
	case !c.Store.Memory && c.Store.RedisAddr == "":
		return errors.New("store: redis_addr is required (or use `store: memory`)")
	}
	if !c.Store.Memory && c.Store.Prefix == "" {
		c.Store.Prefix = defaultPrefix
	}
	if len(c.Worlds) == 0 {
		return errors.New("worlds: at least one world is required")
	}
	seen := map[string]bool{}
	for i := range c.Worlds {
		w := &c.Worlds[i]
		if !store.ValidWorld(w.ID) {
			return fmt.Errorf("worlds[%d]: id %q: want 1-32 of [a-z0-9-]", i, w.ID)
		}
		if seen[w.ID] {
			return fmt.Errorf("worlds[%d]: duplicate world id %q", i, w.ID)
		}
		seen[w.ID] = true
		if w.Ruleset == "" {
			w.Ruleset = "classic"
		}
		if _, err := game.RulesetByName(w.Ruleset); err != nil {
			return fmt.Errorf("worlds[%d] (%s): %w", i, w.ID, err)
		}
		for name, d := range map[string]Duration{
			"interval": w.Interval, "base_ttl": w.BaseTTL,
			"quest_interval": w.QuestInterval, "quest_duration": w.QuestDuration,
		} {
			if d < 0 {
				return fmt.Errorf("worlds[%d] (%s): %s must not be negative", i, w.ID, name)
			}
		}
	}
	if c.Presence.ChatActivityWindow < 0 {
		return errors.New("presence: chat_activity_window must not be negative")
	}
	if c.Presence.ChatActivityWindow == 0 {
		c.Presence.ChatActivityWindow = Duration(defaultWindow)
	}
	if c.HTTP.Addr == "" {
		c.HTTP.Addr = defaultAddr
	}
	return nil
}
