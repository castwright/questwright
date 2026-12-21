// Command questwright runs the game: every world in the config, each world's
// dashboard at /w/<id>/, and /healthz.
//
//	questwright --config questwright.yaml
//	questwright --config questwright.yaml --console default   # play a world from the terminal
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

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

	var con *server.Console
	senders := func(string) server.Sender { return nil }
	if *console != "" {
		con = server.NewConsole(os.Stdin, os.Stdout, *nick, *console)
		senders = func(world string) server.Sender {
			if world == *console {
				return con
			}
			return nil
		}
	}

	srv, err := server.New(cfg, senders, log)
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	if con != nil && srv.World(*console) == nil {
		return fmt.Errorf("--console %s: no such world in %s", *console, *cfgPath)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if con != nil {
		go func() {
			if err := con.Run(ctx, srv.Deliver); err != nil {
				log.Error("console input failed", "err", err)
			}
			stop() // end of input ends the session
		}()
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
