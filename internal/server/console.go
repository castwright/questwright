package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/castwright/questwright/chat"
)

// ConsoleNetwork is the network name console messages arrive on.
const ConsoleNetwork = "console"

// Console plays one world from a terminal: each line of input is a chat
// message from nick, and the world's replies are printed. It's how you try a
// world before any real chat adapter exists.
type Console struct {
	in          io.Reader
	out         io.Writer
	nick, world string
	mu          sync.Mutex
}

// NewConsole reads lines from in as nick, talking to world, and writes replies
// to out.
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

// Run delivers each input line until input ends or ctx is cancelled. It returns
// nil at the end of input or on cancel, and the read error otherwise.
func (c *Console) Run(ctx context.Context, deliver func(world string, msg chat.Message)) error {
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
				return <-scanErr
			}
			if line == "" {
				continue
			}
			deliver(c.world, chat.Message{
				Network: ConsoleNetwork,
				Channel: "#" + c.world,
				Nick:    c.nick,
				Text:    line,
				Self:    "questwright",
			})
		}
	}
}

var (
	_ chat.Sender  = (*Console)(nil)
	_ chat.Noticer = (*Console)(nil)
)
