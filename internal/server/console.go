package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/internal/adapter"
)

// ConsoleNetwork is the adapter name, and so the network, the console uses.
const ConsoleNetwork = "console"

// Console plays one world from a terminal: each line of input is a chat
// message from nick, and the world's replies are printed. It's an adapter like
// any other; AddConsole binds it to its world.
type Console struct {
	in          io.Reader
	out         io.Writer
	nick, world string
	onEnd       func()
	mu          sync.Mutex
}

// OnEnd sets f to be called when input runs out (Ctrl-D), so the session can
// end the server rather than leave it running with nobody at the keyboard.
func (c *Console) OnEnd(f func()) { c.onEnd = f }

// NewConsole reads lines from in as nick, talking to world, and writes replies
// to out. Bind it with AddConsole.
func NewConsole(in io.Reader, out io.Writer, nick, world string) *Console {
	return &Console{in: in, out: out, nick: nick, world: world}
}

func (c *Console) printf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = fmt.Fprintf(c.out, format, args...)
}

// Say prints a reply.
func (c *Console) Say(_, target, text string) { c.printf("[%s] %s\n", target, text) }

// Action prints an emote.
func (c *Console) Action(_, target, text string) { c.printf("[%s] * %s\n", target, text) }

// Notice prints a private notice.
func (c *Console) Notice(_, target, text string) { c.printf("[notice → %s] %s\n", target, text) }

// Channel is the console's channel in its world.
func (c *Console) Channel() string { return "#" + c.world }

// Run delivers each input line until input ends or ctx is cancelled. It returns
// nil at the end of input or on cancel, and the read error otherwise.
func (c *Console) Run(ctx context.Context, hub adapter.Hub) error {
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(c.in)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
		scanErr <- sc.Err()
		close(lines)
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				err := <-scanErr
				if c.onEnd != nil {
					c.onEnd()
				}
				return err
			}
			if line == "" {
				continue
			}
			hub.Deliver(chat.Message{
				Channel: c.Channel(),
				Nick:    c.nick,
				Text:    line,
				Self:    "questwright",
			})
		}
	}
}

// AddConsole adds con to cfg as the `console` adapter, bound to its world, and
// returns the adapter type that builds it.
func AddConsole(cfg *Config, con *Console) (adapter.Types, error) {
	for i := range cfg.Worlds {
		w := &cfg.Worlds[i]
		if w.ID == con.world && w.Announce == "" && len(w.Channels) == 0 {
			w.Announce = "all" // nobody's chat to keep clear, and you're here to watch
		}
	}
	if err := cfg.AddAdapter(AdapterConfig{Name: ConsoleNetwork, Type: ConsoleNetwork}, con.world, con.Channel()); err != nil {
		return nil, fmt.Errorf("console: %w", err)
	}
	return adapter.Types{ConsoleNetwork: func(string, func(any) error, *slog.Logger) (adapter.Adapter, error) {
		return con, nil
	}}, nil
}

var (
	_ adapter.Adapter = (*Console)(nil)
	_ chat.Noticer    = (*Console)(nil)
)
