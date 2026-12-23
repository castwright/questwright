// Command castwright is the Castwright plugin that brings tips into the game.
// It ships as questwright-castwright, and Castwright starts it: see
// docs/castwright.md.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"syscall"

	"github.com/castwright/questwright/internal/castwright"
)

//go:embed castwright-plugin.toml
var manifest string

var versionLine = regexp.MustCompile(`(?m)^version = "([^"]+)"`)

// version is the manifest's. Castwright refuses a plugin that says another.
func version() string {
	if m := versionLine.FindStringSubmatch(manifest); m != nil {
		return m[1]
	}
	return ""
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "questwright-castwright:", err)
		os.Exit(1)
	}
}

func run() error {
	cfgPath := flag.String("config", "", "path to castwright.yaml (default: questwright/castwright.yaml in your config folder)")
	flag.Parse()

	api, tokenFile := os.Getenv("CASTWRIGHT_API"), os.Getenv("CASTWRIGHT_PLUGIN_TOKEN_FILE")
	if api == "" || tokenFile == "" {
		return errors.New("this is a Castwright plugin, and Castwright starts it: see docs/castwright.md")
	}
	token, err := castwright.ReadToken(tokenFile)
	if err != nil {
		return err
	}
	if *cfgPath == "" {
		if *cfgPath, err = castwright.DefaultConfigPath(); err != nil {
			return err
		}
	}
	cfg, err := castwright.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	p, err := castwright.New(api, token, version(), cfg, log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return p.Run(ctx)
}
