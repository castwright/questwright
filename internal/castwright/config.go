// Package castwright is a Castwright plugin that brings tips into the game. It
// listens to Castwright's stream events and hands donations to a world's tips
// endpoint. Everything else — subs, cheers, raids, Super Chats — already
// reaches the game through its own adapters.
package castwright

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// minToken is the shortest stream token a world accepts.
const minToken = 16

// Config is which world gets the tips.
type Config struct {
	URL   string // the world, like https://quest.example.com/w/default
	Token string // its stream token
}

// DefaultConfigPath is castwright.yaml in the user's config folder. Not in the
// plugin's own folder: that one gets replaced on every update.
func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "questwright", "castwright.yaml"), nil
}

// LoadConfig reads the config and the token file it names.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("no config: create %s with url and token_file", path)
	} else if err != nil {
		return Config{}, err
	}
	var file struct {
		URL       string `yaml:"url"`
		TokenFile string `yaml:"token_file"` // relative to the config
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	world, err := safeURL(file.URL)
	if err != nil {
		return Config{}, fmt.Errorf("%s: url: %w", path, err)
	}
	if !strings.Contains(world, "/w/") {
		return Config{}, fmt.Errorf("%s: url: want the world's address, like https://quest.example.com/w/default", path)
	}
	if file.TokenFile == "" {
		return Config{}, fmt.Errorf("%s: token_file: want the path of a file holding the world's stream token", path)
	}
	if !filepath.IsAbs(file.TokenFile) {
		file.TokenFile = filepath.Join(filepath.Dir(path), file.TokenFile)
	}
	token, err := ReadToken(file.TokenFile)
	if err != nil {
		return Config{}, fmt.Errorf("%s: token_file: %w", path, err)
	}
	if len(token) < minToken {
		return Config{}, fmt.Errorf("%s: a stream token has at least %d characters", file.TokenFile, minToken)
	}
	return Config{URL: world, Token: token}, nil
}

// ReadToken reads a token from its file.
func ReadToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// safeURL checks an address a token gets sent to: https, or http that never
// leaves this machine. It drops a trailing slash.
func safeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("want an https:// address")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("want a plain address, with no password, ? or #")
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		return "", errors.New("http:// would send the token in the clear: use https, or localhost")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}
