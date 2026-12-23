package castwright

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, yaml, token string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "castwright.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stream-token"), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfig(t *testing.T) {
	path := writeConfig(t, "url: https://quest.example.com/w/default/\ntoken_file: stream-token\n", worldToken+"\n")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URL != "https://quest.example.com/w/default" || cfg.Token != worldToken {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestLoadConfigRefuses(t *testing.T) {
	const good = "url: http://localhost:8080/w/default\n"
	for name, c := range map[string]struct{ yaml, token, want string }{
		"no url":        {"token_file: stream-token\n", worldToken, "url"},
		"no token file": {good, worldToken, "token_file"},
		"missing file":  {good + "token_file: nope\n", worldToken, "nope"},
		"short token":   {good + "token_file: stream-token\n", "short", "16"},
		"typo":          {good + "token_fiel: stream-token\n", worldToken, "token_fiel"},
		"not a world":   {"url: http://localhost:8080\ntoken_file: stream-token\n", worldToken, "/w/"},
		"plain http":    {"url: http://quest.example.com/w/default\ntoken_file: stream-token\n", worldToken, "https"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadConfig(writeConfig(t, c.yaml, c.token))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to mention %q", err, c.want)
			}
		})
	}
	missing := filepath.Join(t.TempDir(), "castwright.yaml")
	if _, err := LoadConfig(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("err = %v, want it to say where the file goes", err)
	}
}

func TestSafeURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://quest.example.com/w/a":     true,
		"http://localhost:8080/w/a":         true,
		"http://127.0.0.1:8080/w/a":         true,
		"http://[::1]:8080/w/a":             true,
		"http://192.168.1.5:8080/w/a":       false, // the token would cross the network in the clear
		"http://localhost.example.com/w/a":  false,
		"http://127.0.0.1.example.com/w/a":  false,
		"https://user:pass@example.com/w/a": false,
		"https://example.com/w/a?token=x":   false,
		"ftp://localhost/w/a":               false,
		"localhost:8080/w/a":                false,
		"":                                  false,
	} {
		if _, err := safeURL(raw); (err == nil) != ok {
			t.Errorf("safeURL(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
}
