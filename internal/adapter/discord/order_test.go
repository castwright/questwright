package discord

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/internal/adapter"
)

// slowHub is still busy with "one" when "two" comes in.
type slowHub struct {
	adapter.Hub
	two  chan struct{} // closed once "two" is here
	done chan string
}

func (h slowHub) Deliver(m chat.Message) {
	if m.Text == "one" {
		select {
		case <-h.two:
		case <-time.After(50 * time.Millisecond): // it's waiting its turn
		}
	} else {
		close(h.two)
	}
	h.done <- m.Text
}

// Two quick commands reach the game in the order they were typed, through the real
// discordgo.
func TestMessagesStayInOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gateway" {
			_, _ = fmt.Fprintf(w, `{"url":"ws%s"}`, strings.TrimPrefix("http://"+r.Host, "http"))
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		send := func(s string) { _ = conn.WriteMessage(websocket.TextMessage, []byte(s)) }
		send(`{"op":10,"d":{"heartbeat_interval":45000}}`)
		_, _, _ = conn.ReadMessage() // identify
		send(`{"op":0,"s":1,"t":"READY","d":{"session_id":"x","user":{"id":"bot1"}}}`)
		for i, text := range []string{"one", "two"} {
			send(fmt.Sprintf(`{"op":0,"s":%d,"t":"MESSAGE_CREATE","d":{"channel_id":"c","guild_id":"g","content":%q,"author":{"id":"42"}}}`, i+2, text))
		}
		for err == nil { // until the client goes
			_, _, err = conn.ReadMessage()
		}
	}))
	defer srv.Close()
	old := discordgo.EndpointGateway
	discordgo.EndpointGateway = srv.URL + "/gateway"
	defer func() { discordgo.EndpointGateway = old }()

	a, err := New(env)("dc", func(v any) error { v.(*Config).TokenEnv = "DISCORD_TOKEN"; return nil }, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	hub := slowHub{two: make(chan struct{}), done: make(chan string, 2)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- a.Run(ctx, hub) }()
	for _, want := range []string{"one", "two"} {
		select {
		case got := <-hub.done:
			if got != want {
				t.Errorf("handled %q; want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("never heard %q", want)
		}
	}
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}
