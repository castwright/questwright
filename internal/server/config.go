// Package server runs questwright: one game per configured world, the
// per-world pages and APIs, and the presence sources that feed them. Platform
// adapters (Phase 2) deliver chat into it; until then the console adapter does.
package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/look"
	"github.com/castwright/questwright/internal/studio"
	"github.com/castwright/questwright/store"
)

// Config is questwright.yaml. Secrets never live in it: *_env fields name the
// environment variable that holds one.
type Config struct {
	Store       StoreConfig       `yaml:"store"`
	Adapters    []AdapterConfig   `yaml:"adapters"`
	Worlds      []WorldConfig     `yaml:"worlds"`
	Presence    PresenceConfig    `yaml:"presence"`
	HTTP        HTTPConfig        `yaml:"http"`
	Connections ConnectionsConfig `yaml:"connections"`
	Login       LoginConfig       `yaml:"login"`
	Network     NetworkConfig     `yaml:"network"`
}

// NetworkConfig is for hosting other people's streams: whether they can sign up
// at /studio, and where they play.
type NetworkConfig struct {
	// Enrollment is off (the default: there's no /studio), invite or open.
	Enrollment string `yaml:"enrollment"`
	// SharedWorld is the ID of the world streamers join unless they want their
	// own. The server makes it, so it can't be one of Worlds.
	SharedWorld string `yaml:"shared_world"`
	// MaxWorlds is how many worlds of their own streamers can have, between them.
	// 0 is none: everyone shares.
	MaxWorlds *int `yaml:"max_worlds"`
	// MaxChannels is how many channels an adapter plays in at most, the config's
	// included. It only stops new ones.
	MaxChannels int `yaml:"max_channels"`
	// AlertsWebhookEnv names the variable with a Discord webhook's address in it.
	// Streamers signing up and leaving are posted there.
	AlertsWebhookEnv string `yaml:"alerts_webhook_env"`
	// Contact is who streamers ask for an invite. Anyone can see it.
	Contact ContactConfig `yaml:"contact"`
}

// ContactConfig is a name, and optionally where to find them.
type ContactConfig struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"` // https:// or mailto:
}

func (c ContactConfig) look() look.Contact { return look.Contact(c) }

func (n NetworkConfig) on() bool { return n.Enrollment != "" && n.Enrollment != studio.Off }

// LoginConfig is viewer sign-in for the play client. It shares the secrets key
// (connections.secrets_key_env) and http.public_url with connections, and a
// platform's OAuth app can be the same one the adapters connect through.
type LoginConfig struct {
	// Providers by platform: twitch, youtube, kick, discord.
	Providers map[string]LoginProviderConfig `yaml:"providers"`
}

// LoginProviderConfig is one platform's OAuth app for sign-in. The URLs
// default to the platform's own; override them only for testing or a proxy.
type LoginProviderConfig struct {
	ClientID        string `yaml:"client_id"`
	ClientSecretEnv string `yaml:"client_secret_env"`
	AuthURL         string `yaml:"auth_url"`
	TokenURL        string `yaml:"token_url"`
	APIURL          string `yaml:"api_url"`
}

// ConnectionsConfig is the OAuth side: the apps adapters sign in through, the
// key grants are encrypted with, and the token that guards /connect.
type ConnectionsConfig struct {
	SecretsKeyEnv string `yaml:"secrets_key_env"` // base64 32-byte key
	AdminTokenEnv string `yaml:"admin_token_env"`
	// Providers by adapter type: twitch, youtube, kick.
	Providers map[string]ProviderConfig `yaml:"providers"`
}

// ProviderConfig is one platform's OAuth app. The URLs and scopes default to
// the platform's own; override them only for testing or a proxy.
type ProviderConfig struct {
	ClientID        string   `yaml:"client_id"`
	ClientSecretEnv string   `yaml:"client_secret_env"`
	AuthURL         string   `yaml:"auth_url"`
	TokenURL        string   `yaml:"token_url"`
	RevokeURL       string   `yaml:"revoke_url"`
	APIURL          string   `yaml:"api_url"` // for asking whose grant it is
	BotScopes       []string `yaml:"bot_scopes"`
	ChannelScopes   []string `yaml:"channel_scopes"`
}

// StoreConfig is the scalar `memory`, a mapping with sqlite_path or
// postgres_url_env, or a Redis mapping.
type StoreConfig struct {
	Memory           bool   `yaml:"-"`
	SQLitePath       string `yaml:"sqlite_path"` // relative to the working directory
	RedisAddr        string `yaml:"redis_addr"`
	RedisPasswordEnv string `yaml:"redis_password_env"`
	Prefix           string `yaml:"prefix"`
	PostgresURLEnv   string `yaml:"postgres_url_env"` // the URL has a password in it

	set bool
}

// UnmarshalYAML accepts `store: memory` or a mapping of one store's settings.
func (s *StoreConfig) UnmarshalYAML(n *yaml.Node) error {
	s.set = true
	if n.Kind == yaml.ScalarNode {
		if n.Value != "memory" {
			// Not repeated: it could be a URL with a password in it.
			return fmt.Errorf("line %d: store: want `memory`, or a mapping with sqlite_path, redis_addr or postgres_url_env", n.Line)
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
	// Announce is what the bot says in chat unprompted: "all", "big" or "none".
	// Empty is the ruleset's own: big for stream, all for classic.
	Announce string `yaml:"announce"`
	// Live is empty (follow the bound channels' streams) or "always": count
	// heartbeats with nothing on air. Worlds with no Twitch, YouTube or Kick
	// channel are always live.
	Live     string              `yaml:"live"`
	Presence WorldPresenceConfig `yaml:"presence"`
	// StreamTokenEnv names the variable holding this world's stream token,
	// which the streamer's own tools (an overlay) sign their requests with.
	StreamTokenEnv string `yaml:"stream_token_env"`
	// SpritePack is a folder with a Spritewright sprite pack: what this world's
	// heroes look like in the play page's fights. Empty is the built-in art.
	SpritePack string `yaml:"sprite_pack"`
	// Channels this world plays in. A channel belongs to one world only.
	Channels []ChannelBinding `yaml:"channels"`
	// Admins may use the Dungeon Master commands in this world.
	Admins []AdminConfig `yaml:"admins"`
}

// WorldPresenceConfig tunes who counts as here in one world.
type WorldPresenceConfig struct {
	// Strict makes Twitch viewers prove it twice: an open game tab and a spot
	// on the channel's chatters list. Other platforms have no such list, so
	// for them the tab is enough.
	Strict bool `yaml:"strict"`
}

// ChannelBinding puts one channel of one adapter in a world. Network is the
// adapter's name.
type ChannelBinding struct {
	Network string `yaml:"network"`
	Channel string `yaml:"channel"`
	// PageOnly keeps the bot out of the chat: see ChannelSpec.
	PageOnly bool `yaml:"page_only"`
}

// AdapterConfig is one entry under `adapters:`: a name (which becomes the
// network on its messages), a type, and the type's own settings, which the
// type's factory decodes with Decode.
type AdapterConfig struct {
	Name string
	Type string

	settings *yaml.Node // the entry minus name and type; nil when built in code
}

// UnmarshalYAML splits name and type from the type-specific settings.
func (a *AdapterConfig) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: an adapter is a mapping with name and type", n.Line)
	}
	rest := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if v.Kind == yaml.AliasNode && (k.Value == "name" || k.Value == "type") {
			v = v.Alias
		}
		if (k.Value == "name" && a.Name != "") || (k.Value == "type" && a.Type != "") {
			return fmt.Errorf("line %d: this adapter has a second %s", k.Line, k.Value)
		}
		switch k.Value {
		case "name":
			a.Name = v.Value
		case "type":
			a.Type = v.Value
		default:
			rest.Content = append(rest.Content, k, v)
		}
	}
	a.settings = rest
	return nil
}

// Decode strictly decodes the adapter's type-specific settings into v. With v
// nil it insists there are none, so a setting the type doesn't read is an
// error rather than silently ignored.
func (a *AdapterConfig) Decode(v any) error {
	if v == nil {
		v = &struct{}{}
	}
	n := a.settings
	if n == nil {
		n = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if err := decodeStrict(n, v); err != nil {
		return fmt.Errorf("adapter %s (%s): %w", a.Name, a.Type, err)
	}
	return nil
}

// AddAdapter adds an adapter built in code (the console) and binds channel to
// world, with the same checks a config file gets.
func (c *Config) AddAdapter(a AdapterConfig, world, channel string) error {
	var w *WorldConfig
	for i := range c.Worlds {
		if c.Worlds[i].ID == world {
			w = &c.Worlds[i]
		}
	}
	if w == nil {
		return fmt.Errorf("no world %q", world)
	}
	c.Adapters = append(c.Adapters, a)
	w.Channels = append(w.Channels, ChannelBinding{Network: a.Name, Channel: channel})
	if err := c.validateAdapters(); err != nil {
		c.Adapters = c.Adapters[:len(c.Adapters)-1]
		w.Channels = w.Channels[:len(w.Channels)-1]
		return err
	}
	return nil
}

// PresenceConfig tunes the chat-activity presence source.
type PresenceConfig struct {
	ChatActivityWindow Duration `yaml:"chat_activity_window"`
}

// HTTPConfig is where the worlds and /healthz listen.
type HTTPConfig struct {
	Addr string `yaml:"addr"`
	// PublicURL is how browsers and platforms reach this server
	// (https://questwright.example). OAuth redirects and webhooks use it.
	PublicURL string `yaml:"public_url"`
	// PublicAPI serves the read-only API for third parties at /api/v1/.
	PublicAPI bool `yaml:"public_api"`
	// TrustForwarded counts per-address limits by the last X-Forwarded-For
	// address instead of the TCP peer. Turn it on behind one reverse proxy.
	TrustForwarded bool `yaml:"trust_forwarded"`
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
	defaultWorlds = 20 // network.max_worlds

	// network.max_channels. Twitch lets a bot hear about 100.
	defaultChannels = 90
	liveAlways      = "always"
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

func (s *StoreConfig) validate() error {
	switch {
	case s.Memory:
		return nil
	case !s.set:
		return errors.New("store: required (`memory`, or a mapping with sqlite_path, redis_addr or postgres_url_env)")
	case s.PostgresURLEnv != "":
		for _, f := range []struct{ name, value string }{
			{"sqlite_path", s.SQLitePath}, {"redis_addr", s.RedisAddr}, {"redis_password_env", s.RedisPasswordEnv}, {"prefix", s.Prefix},
		} {
			if f.value != "" {
				return fmt.Errorf("store: %s can't be combined with postgres_url_env: pick one store", f.name)
			}
		}
		if strings.Contains(s.PostgresURLEnv, ":") {
			return errors.New("store: postgres_url_env is the name of an environment variable, not the URL itself")
		}
		return nil
	case s.SQLitePath != "":
		for _, f := range []struct{ name, value string }{
			{"redis_addr", s.RedisAddr}, {"redis_password_env", s.RedisPasswordEnv}, {"prefix", s.Prefix},
		} {
			if f.value != "" {
				return fmt.Errorf("store: %s is a Redis setting and can't be combined with sqlite_path: pick one store", f.name)
			}
		}
		return nil
	case s.RedisAddr == "":
		return errors.New("store: sqlite_path, redis_addr or postgres_url_env is required (or use `store: memory`)")
	}
	if s.Prefix == "" {
		s.Prefix = defaultPrefix
	}
	return nil
}

func (c *Config) validate() error {
	if err := c.Store.validate(); err != nil {
		return err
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
		rules, err := game.RulesetByName(w.Ruleset)
		if err != nil {
			return fmt.Errorf("worlds[%d] (%s): %w", i, w.ID, err)
		}
		if _, err := game.AnnounceByName(w.Announce, rules); err != nil {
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
	if err := c.validateAdapters(); err != nil {
		return err
	}
	if err := c.validateAdmins(); err != nil {
		return err
	}
	if err := c.validatePresence(); err != nil {
		return err
	}
	if err := c.validateConnections(); err != nil {
		return err
	}
	if err := c.validateLogin(); err != nil {
		return err
	}
	if err := c.validateNetwork(); err != nil {
		return err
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

var validAdapterName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// bindingKey is how a channel is looked up: network plus the channel folded
// to lower case (IRC and Twitch channel names are case-insensitive).
func bindingKey(network, channel string) string {
	return network + "\x00" + strings.ToLower(channel)
}

func (c *Config) validateAdapters() error {
	names := map[string]bool{}
	for i, a := range c.Adapters {
		switch {
		case a.Name == "":
			return fmt.Errorf("adapters[%d]: name is required", i)
		case !validAdapterName.MatchString(a.Name):
			return fmt.Errorf("adapters[%d]: name %q: want 1-32 of [a-z0-9-]", i, a.Name)
		case a.Type == "":
			return fmt.Errorf("adapters[%d] (%s): type is required", i, a.Name)
		case names[a.Name]:
			return fmt.Errorf("adapters[%d]: duplicate adapter name %q", i, a.Name)
		}
		names[a.Name] = true
	}
	bound, types := map[string]string{}, c.adapterTypes()
	for _, w := range c.Worlds {
		for j, b := range w.Channels {
			switch {
			case b.Network == "":
				return fmt.Errorf("worlds (%s): channels[%d]: network is required", w.ID, j)
			case !names[b.Network]:
				return fmt.Errorf("worlds (%s): channels[%d]: no adapter named %q", w.ID, j, b.Network)
			case b.Channel == "":
				return fmt.Errorf("worlds (%s): channels[%d]: channel is required", w.ID, j)
			case b.PageOnly && !studio.CanPageOnly(types[b.Network]):
				return fmt.Errorf("worlds (%s): channels[%d]: page_only works on Twitch and YouTube, and %s is %s", w.ID, j, b.Network, types[b.Network])
			}
			k := bindingKey(b.Network, b.Channel)
			if other, ok := bound[k]; ok {
				return fmt.Errorf("worlds (%s): %s %s is already bound to world %s", w.ID, b.Network, b.Channel, other)
			}
			bound[k] = w.ID
		}
	}
	return nil
}

func (c *Config) validatePresence() error {
	types := c.adapterTypes()
	for _, w := range c.Worlds {
		if w.Live != "" && w.Live != liveAlways {
			return fmt.Errorf("worlds (%s): live %q: want always, or leave it out to follow the stream", w.ID, w.Live)
		}
		if !w.Presence.Strict {
			continue
		}
		if w.Ruleset != "stream" {
			return fmt.Errorf("worlds (%s): presence.strict needs ruleset: stream", w.ID)
		}
		if !slices.ContainsFunc(w.Channels, func(b ChannelBinding) bool { return types[b.Network] == "twitch" }) {
			return fmt.Errorf("worlds (%s): presence.strict needs a Twitch channel: it checks Twitch's chatters list", w.ID)
		}
	}
	return nil
}

// adapterTypes maps each adapter's name to its type.
func (c *Config) adapterTypes() map[string]string {
	out := make(map[string]string, len(c.Adapters))
	for _, a := range c.Adapters {
		out[a.Name] = a.Type
	}
	return out
}

func (c *Config) validateConnections() error {
	cc := &c.Connections
	if len(cc.Providers) == 0 {
		return nil
	}
	switch {
	case cc.SecretsKeyEnv == "":
		return errors.New("connections: secrets_key_env is required to store grants")
	case cc.AdminTokenEnv == "":
		return errors.New("connections: admin_token_env is required to guard /connect")
	case !strings.HasPrefix(c.HTTP.PublicURL, "https://") && !strings.HasPrefix(c.HTTP.PublicURL, "http://"):
		return errors.New("connections: http.public_url (https://…) is required for sign-in redirects")
	}
	c.HTTP.PublicURL = strings.TrimRight(c.HTTP.PublicURL, "/")
	for typ, p := range cc.Providers {
		ep, known := connections.Endpoints[typ]
		switch {
		case p.ClientID == "":
			return fmt.Errorf("connections.providers.%s: client_id is required", typ)
		case p.ClientSecretEnv == "":
			return fmt.Errorf("connections.providers.%s: client_secret_env is required", typ)
		case !known && (p.AuthURL == "" || p.TokenURL == ""):
			return fmt.Errorf("connections.providers.%s: unknown platform; give auth_url and token_url", typ)
		}
		if p.AuthURL == "" {
			p.AuthURL = ep.AuthURL
		}
		if p.TokenURL == "" {
			p.TokenURL = ep.TokenURL
		}
		if p.RevokeURL == "" {
			p.RevokeURL = ep.RevokeURL
		}
		if p.APIURL == "" {
			p.APIURL = ep.APIURL
		}
		if p.BotScopes == nil {
			p.BotScopes = ep.BotScopes
		}
		if p.ChannelScopes == nil {
			p.ChannelScopes = ep.ChannelScopes
		}
		cc.Providers[typ] = p
	}
	return nil
}

func (c *Config) validateLogin() error {
	lc := &c.Login
	if len(lc.Providers) == 0 {
		return nil
	}
	switch {
	case c.Connections.SecretsKeyEnv == "":
		return errors.New("login: connections.secrets_key_env is required (sign-in seals its cookies with it)")
	case !strings.HasPrefix(c.HTTP.PublicURL, "https://") && !strings.HasPrefix(c.HTTP.PublicURL, "http://"):
		return errors.New("login: http.public_url (https://…) is required for sign-in redirects")
	}
	c.HTTP.PublicURL = strings.TrimRight(c.HTTP.PublicURL, "/")
	for typ, p := range lc.Providers {
		pl, known := login.Platforms[typ]
		switch {
		case !known:
			return fmt.Errorf("login.providers.%s: unknown platform; sign-in supports twitch, youtube, kick and discord", typ)
		case p.ClientID == "":
			return fmt.Errorf("login.providers.%s: client_id is required", typ)
		case p.ClientSecretEnv == "":
			return fmt.Errorf("login.providers.%s: client_secret_env is required", typ)
		}
		if p.AuthURL == "" {
			p.AuthURL = pl.AuthURL
		}
		if p.TokenURL == "" {
			p.TokenURL = pl.TokenURL
		}
		if p.APIURL == "" {
			p.APIURL = pl.APIURL
		}
		lc.Providers[typ] = p
	}
	return nil
}

// validateNetwork runs after connections and login, which it needs.
func (c *Config) validateNetwork() error {
	n := &c.Network
	switch n.Enrollment {
	case "", studio.Off, studio.Invite, studio.Open:
	default:
		return fmt.Errorf("network: enrollment %q: want off, invite or open", n.Enrollment)
	}
	if u := n.Contact.URL; u != "" {
		if n.Contact.Name == "" {
			return errors.New("network: contact has a url and no name to show for it")
		}
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "mailto:") {
			return fmt.Errorf("network: contact url %q: want https://… or mailto:…", u)
		}
	}
	if n.MaxWorlds == nil {
		most := defaultWorlds
		n.MaxWorlds = &most
	}
	if strings.Contains(n.AlertsWebhookEnv, "/") {
		return errors.New("network: alerts_webhook_env is the name of an environment variable, not the address itself")
	}
	if n.MaxChannels == 0 {
		n.MaxChannels = defaultChannels
	}
	if n.MaxChannels < 0 {
		return errors.New("network: max_channels must be more than 0")
	}
	if *n.MaxWorlds < 0 {
		return errors.New("network: max_worlds must not be negative")
	}
	if !n.on() {
		return nil
	}
	if !store.ValidWorld(n.SharedWorld) {
		return fmt.Errorf("network: shared_world %q: want 1-32 of [a-z0-9-]. It's in every link to the world, so pick one to keep", n.SharedWorld)
	}
	if slices.ContainsFunc(c.Worlds, func(w WorldConfig) bool { return w.ID == n.SharedWorld }) {
		return fmt.Errorf("network: shared_world %s is under worlds: too, and channels can't join one of those while the server runs. Take it out of worlds, or pick another ID", n.SharedWorld)
	}
	if len(c.enrollable()) == 0 {
		return errors.New("network: enrollment needs a platform streamers can connect: an adapter of type twitch, youtube or kick, with a provider under both connections and login")
	}
	return nil
}

// enrollable is the platforms a streamer can connect a channel on: there's an
// adapter to play there, and apps to grant access and to sign in with.
func (c *Config) enrollable() []string {
	var out []string
	for _, typ := range studioPlatforms {
		_, connects := c.Connections.Providers[typ]
		_, signsIn := c.Login.Providers[typ]
		if connects && signsIn && slices.ContainsFunc(c.Adapters, func(a AdapterConfig) bool { return a.Type == typ }) {
			out = append(out, typ)
		}
	}
	return out
}
