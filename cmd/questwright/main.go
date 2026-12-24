// Command questwright runs the game: every world in the config, each world's
// play page at /w/<id>/, and /healthz.
//
//	questwright --config questwright.yaml
//	questwright --config questwright.yaml --console default   # play a world from the terminal
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"syscall"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/discord"
	"github.com/castwright/questwright/internal/adapter/irc"
	"github.com/castwright/questwright/internal/adapter/kick"
	"github.com/castwright/questwright/internal/adapter/twitch"
	"github.com/castwright/questwright/internal/adapter/youtube"
	"github.com/castwright/questwright/internal/server"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "questwright:", err)
		os.Exit(1)
	}
}

func run() error {
	cfgPath := flag.String("config", "questwright.yaml", "path to the config file")
	console := flag.String("console", "", "play this world from the terminal: stdin is chat, replies go to stdout")
	nick := flag.String("nick", defaultNick(), "your nick in --console mode")
	flag.Parse()

	cfg, err := server.Load(*cfgPath)
	if err != nil {
		return err
	}
	// Logs go to stderr so they don't interleave with a console session.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The chat adapter types a config's `adapters:` can use.
	types := adapter.Types{
		"irc":     irc.New(os.Getenv),
		"discord": discord.New(os.Getenv),
		"twitch":  twitch.New(),
		"youtube": youtube.New(),
		"kick":    kick.New(),
	}
	if *console != "" {
		con := server.NewConsole(os.Stdin, os.Stdout, *nick, *console)
		con.OnEnd(stop) // end of input ends the session
		ct, err := server.AddConsole(cfg, con)
		if err != nil {
			return fmt.Errorf("--console %s: %w", *console, err)
		}
		maps.Copy(types, ct)
	}

	srv, err := server.New(cfg, types, log)
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	if *console != "" {
		fmt.Printf("questwright console: you are %s in world %s. Type !rpg to join; Ctrl-D to quit.\n", *nick, *console)
	}
	return srv.Run(ctx)
}

func defaultNick() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "player"
}
