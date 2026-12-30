// Package live is a world's live game API: JSON snapshots of the hero, the
// boards and the world, plus one Server-Sent Events stream that pushes what
// changes. Public events go to everyone watching the world; a signed-in
// viewer's stream also carries their own hero's sheet as it changes.
//
// Fan-out is in-process: one API per world, fed by game.Manager's publish
// hook. Running several hosts against one world is #18's problem.
package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/ratelimit"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// Defaults for Config's zero values.
const (
	DefaultMaxPerSession = 3
	DefaultMaxPerIP      = 20
	DefaultBuffer        = 256 // a tick with 100 heroes on a stream world sends about 100 frames at once
	DefaultRing          = 256
	DefaultPing          = 15 * time.Second
	writeTimeout         = 10 * time.Second
	inboxSize            = 1024
	boardSize            = 25
	mapLimit             = 200
	hallSize             = 10
)

// Viewer is who is asking: their account (which is also their hero's key) and
// an opaque, non-secret id for their session.
type Viewer struct {
	Account string
	Session string
	CSRF    string // what a POST must echo in X-CSRF-Token
}

// Config builds an API.
type Config struct {
	World string        // the world's ID, stamped on heartbeats
	Store store.Store   // the world-scoped store
	Game  *game.Manager // its publish hook is taken over by New
	// Viewer returns the signed-in viewer, if any. nil means nobody is ever
	// signed in (no login configured). An error means it couldn't find out.
	Viewer func(*http.Request) (Viewer, bool, error)
	// Beat takes a signed-in tab's heartbeats. nil turns the endpoint off.
	Beat func(presence.Beat) presence.BeatResult
	// Enlist makes a hero for a signed-in account that has none here. nil turns
	// the endpoint off: in classic worlds you join the channel instead.
	Enlist func(account string)
	// NoAdmins leaves the admin commands out of the help: nobody here can use
	// them.
	NoAdmins bool
	// Stream describes the world for its client. nil leaves it out.
	Stream func() StreamInfo
	// TrustForwarded takes the client address from the last X-Forwarded-For
	// entry, for running behind one reverse proxy.
	TrustForwarded bool
	Log            *slog.Logger

	// StreamToken guards what only the streamer's own tools may see. Empty
	// turns those endpoints off.
	StreamToken string
	// Chatters lists a hero's identities in this world's own chats.
	Chatters func(ctx context.Context, key string) []Chatter
	// Tip hands the game a tip in cents, 0 if nobody knows, and reports whether
	// it helped a hero. nil turns the endpoint off.
	Tip func(cents int64) bool
	// GoingLive has the platforms that don't tell us checked for a broadcast, and
	// says how many channels that is. Without it there's no /api/live for the
	// world's own token.
	GoingLive func() int
	// Streamer says whose tools a token is for, in a world where each streamer
	// has their own. StreamToken, Chatters and Tip are for the world's one token;
	// this is beside them, and nil when there's only that. An error means it can't
	// tell right now.
	Streamer func(ctx context.Context, token string) (Streamer, bool, error)
	Now      func() time.Time // for rate limits; nil is time.Now

	MaxPerSession int           // SSE streams per signed-in session
	MaxPerIP      int           // SSE streams per client address
	Buffer        int           // frames queued per stream before it's dropped as slow
	Ring          int           // public events kept for Last-Event-ID resume
	Ping          time.Duration // how often a quiet stream says it's still there
}

// StreamInfo is what a client needs to know about a world beyond its state.
type StreamInfo struct {
	World    string    `json:"world"`
	Ruleset  string    `json:"ruleset"`
	Live     bool      `json:"live"`     // heartbeats count right now
	Channels []Channel `json:"channels"` // where to watch
}

// Channel is one stream a world plays on.
type Channel struct {
	Platform string `json:"platform"`        // twitch, youtube or kick
	Channel  string `json:"channel"`         // login, channel ID or slug
	Title    string `json:"title,omitempty"` // what people call it, if a streamer connected it
	Live     bool   `json:"live,omitempty"`
	PageOnly bool   `json:"page_only,omitempty"` // there's no bot in its chat
}

// frame is one SSE message.
type frame struct {
	id    uint64
	event string
	data  []byte
}

type sub struct {
	hero    string // the viewer's hero key; "" when signed out
	session string
	ip      string
	ch      chan frame
	gone    chan struct{} // closed when the hub drops this stream: too slow, or the world is gone
	once    sync.Once
}

func (s *sub) drop() { s.once.Do(func() { close(s.gone) }) }

// API serves one world's live API.
type API struct {
	c     Config
	log   *slog.Logger
	inbox chan game.Event

	mu   sync.Mutex
	seq  uint64  // id of the newest public event
	ring []frame // the newest public events, oldest first
	subs map[*sub]struct{}

	closed bool // the world is gone

	tools map[string]*tools // Streamer.Key → what their tools have used up; under mu

	acts ratelimit.ByAddress

	// Every open page fetches these again when something happens.
	worlds shared[worldView]
	tops   shared[[]game.CharView]
}

// New builds the API and installs it as g's publisher. Call Run to start
// delivering events.
func New(c Config) *API {
	if c.MaxPerSession <= 0 {
		c.MaxPerSession = DefaultMaxPerSession
	}
	if c.MaxPerIP <= 0 {
		c.MaxPerIP = DefaultMaxPerIP
	}
	if c.Buffer <= 0 {
		c.Buffer = DefaultBuffer
	}
	if c.Ring <= 0 {
		c.Ring = DefaultRing
	}
	if c.Ping <= 0 {
		c.Ping = DefaultPing
	}
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	a := &API{
		c: c, log: c.Log, inbox: make(chan game.Event, inboxSize), subs: map[*sub]struct{}{},
		tools: map[string]*tools{}, acts: ratelimit.ByAddress{Max: actRate},
	}
	// Start from the clock, not 0, so ids keep rising across restarts and one
	// from the last run is never taken for one of ours. In milliseconds: no
	// world has a thousand events a second, and JavaScript reads it exactly.
	a.seq = uint64(time.Now().UnixMilli())
	c.Game.SetPublisher(a.enqueue)
	return a
}

// enqueue is the game's publish hook: it never blocks the game.
func (a *API) enqueue(e game.Event) {
	select {
	case a.inbox <- e:
	default:
		a.log.Warn("live: event inbox full, event dropped", "kind", e.Kind)
	}
}

// Run turns game events into stream frames until ctx is cancelled.
func (a *API) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-a.inbox:
			a.handle(ctx, e)
		}
	}
}

var errClosed = errors.New("no such world")

// Close ends every open stream and refuses new ones. It's for a world that's
// going away while the server runs.
func (a *API) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for s := range a.subs {
		delete(a.subs, s)
		s.drop()
	}
}

// Drop ends the open streams that show hero its private sheet. The clients come
// straight back, and are asked who they are again.
func (a *API) Drop(hero string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for s := range a.subs {
		if s.hero == hero {
			delete(a.subs, s)
			s.drop()
		}
	}
}

type feedData struct {
	Ts   int64    `json:"ts"`
	Text string   `json:"text"`
	Who  []string `json:"who,omitempty"`
}

type levelData struct {
	Key   string `json:"key"` // a heroID
	Name  string `json:"name"`
	Level int64  `json:"level"`
}

type onlineData struct {
	Key    string `json:"key"` // a heroID
	Name   string `json:"name"`
	Online bool   `json:"online"`
	game.Figure
}

func (a *API) online(ctx context.Context, key string, on bool) onlineData {
	f, _ := game.ReadFigure(ctx, a.c.Store, key)
	return onlineData{Key: a.heroID(ctx, key), Name: game.HeroName(ctx, a.c.Store, key), Online: on, Figure: f}
}

// movesData is where everyone online stands after a tick.
type movesData struct {
	Secs   float64 `json:"secs"` // until the next one, if all's well
	Heroes []place `json:"heroes"`
}

type place struct {
	Key string `json:"key"` // a heroID
	X   int    `json:"x"`
	Y   int    `json:"y"`
}

// moves tells every open stream where the online heroes are. With none open it
// reads nothing.
func (a *API) moves(ctx context.Context) {
	a.mu.Lock()
	watched := len(a.subs) > 0
	a.mu.Unlock()
	if !watched {
		return
	}
	out := movesData{Secs: a.c.Game.Interval().Seconds(), Heroes: []place{}}
	for _, key := range a.c.Game.Online() {
		if len(out.Heroes) == mapLimit {
			break
		}
		if x, y, ok := game.ReadPlace(ctx, a.c.Store, key); ok {
			out.Heroes = append(out.Heroes, place{Key: a.heroID(ctx, key), X: x, Y: y})
		}
	}
	a.passing("moves", out)
}

type fightData struct {
	Key  string `json:"key"` // a heroID
	Name string `json:"name"`
	*game.Fight
}

type delveData struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	*game.Delve
}

type townData struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	*game.Visit
}

type duelist struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Power int64  `json:"power"`
}

type duelData struct {
	Key  string `json:"key"` // the challenger's
	Name string `json:"name"`
	*game.Duel
	Rival duelist `json:"rival"`
}

func (a *API) handle(ctx context.Context, e game.Event) {
	switch e.Kind {
	case game.EventFeed:
		a.public("feed", feedData{Ts: e.Ts, Text: e.Text, Who: e.Who})
	case game.EventLevel:
		lvl, _ := a.c.Game.HeroLevel(e.Hero)
		a.public("level", levelData{Key: a.heroID(ctx, e.Hero), Name: game.HeroName(ctx, a.c.Store, e.Hero), Level: lvl})
	case game.EventBoss:
		boss, _ := game.ReadWorldBoss(ctx, a.c.Store)
		a.public("boss", boss)
	case game.EventOnline, game.EventOffline:
		a.public("online", a.online(ctx, e.Hero, e.Kind == game.EventOnline))
	case game.EventLook:
		if a.c.Game.IsOnline(e.Hero) {
			a.public("online", a.online(ctx, e.Hero, true)) // drawn afresh
		}
		a.private(ctx, e.Hero)
	case game.EventMoves:
		a.moves(ctx)
	case game.EventHero:
		a.private(ctx, e.Hero)
	case game.EventFight:
		a.passing("fight", fightData{Key: a.heroID(ctx, e.Hero), Name: game.HeroName(ctx, a.c.Store, e.Hero), Fight: e.Fight})
	case game.EventDelve:
		a.passing("delve", delveData{Key: a.heroID(ctx, e.Hero), Name: game.HeroName(ctx, a.c.Store, e.Hero), Delve: e.Delve})
	case game.EventRaid:
		a.passing("raid", e.Raid)
	case game.EventTown:
		a.passing("town", townData{Key: a.heroID(ctx, e.Hero), Name: game.HeroName(ctx, a.c.Store, e.Hero), Visit: e.Visit})
	case game.EventDuel:
		a.passing("duel", duelData{
			Key: a.heroID(ctx, e.Hero), Name: game.HeroName(ctx, a.c.Store, e.Hero), Duel: e.Duel,
			Rival: duelist{Key: a.heroID(ctx, e.Duel.Rival), Name: game.HeroName(ctx, a.c.Store, e.Duel.Rival), Power: e.Duel.RivalPower},
		})
	}
}

// heroID stands in for a hero's key in everything we send: which account a
// hero is kept under is private.
func (a *API) heroID(ctx context.Context, key string) string {
	return game.HeroID(ctx, a.c.Store, key)
}

// public numbers an event, keeps it for resume and sends it to every stream.
func (a *API) public(event string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seq++
	f := frame{id: a.seq, event: event, data: data}
	a.ring = append(a.ring, f)
	if len(a.ring) > a.c.Ring {
		a.ring = a.ring[len(a.ring)-a.c.Ring:]
	}
	for s := range a.subs {
		a.send(s, f)
	}
}

// passing sends what only matters while it happens to every stream. It takes no
// number of its own and isn't kept: whoever missed it isn't told later.
func (a *API) passing(event string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for s := range a.subs {
		a.send(s, frame{id: a.seq, event: event, data: data})
	}
}

// private sends hero's sheet to that hero's own streams, if any are open.
func (a *API) private(ctx context.Context, hero string) {
	a.mu.Lock()
	var to []*sub
	for s := range a.subs {
		if s.hero == hero {
			to = append(to, s)
		}
	}
	a.mu.Unlock()
	if len(to) == 0 {
		return // nobody is watching this hero: don't read the sheet
	}
	f, ok := a.heroFrame(ctx, hero)
	if !ok {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f.id = a.seq
	for _, s := range to {
		if _, open := a.subs[s]; open {
			a.send(s, f)
		}
	}
}

func (a *API) heroFrame(ctx context.Context, hero string) (frame, bool) {
	view, ok := a.ownView(ctx, hero)
	if !ok {
		return frame{}, false
	}
	data, err := json.Marshal(view)
	if err != nil {
		return frame{}, false
	}
	return frame{event: "hero", data: data}, true
}

// send queues f for s, dropping s if it can't keep up. Caller holds a.mu.
func (a *API) send(s *sub, f frame) {
	select {
	case s.ch <- f:
	default:
		delete(a.subs, s)
		s.drop()
		a.log.Info("live: slow stream dropped", "ip", s.ip)
	}
}

// Handler serves the API under /api/; mount it with the world prefix stripped.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", a.me)
	mux.HandleFunc("GET /api/hero/{key}", a.hero)
	mux.HandleFunc("GET /api/boards", a.boards)
	mux.HandleFunc("GET /api/world", a.world)
	mux.HandleFunc("GET /api/help", a.help)
	mux.HandleFunc("GET /api/hall", a.hall)
	mux.HandleFunc("GET /api/bestiary", a.bestiary)
	mux.HandleFunc("GET /api/guild", a.guild)
	mux.HandleFunc("GET /api/party", a.party)
	mux.HandleFunc("GET /api/stream", a.stream)
	mux.HandleFunc("POST /api/act", a.act)
	if a.c.StreamToken != "" || a.c.Streamer != nil {
		mux.HandleFunc("GET /api/overlay", a.overlay)
		if a.c.Tip != nil || a.c.Streamer != nil {
			mux.HandleFunc("POST /api/tips", a.tip)
		}
		if a.c.GoingLive != nil || a.c.Streamer != nil {
			mux.HandleFunc("POST /api/live", a.goingLive)
		}
	}
	if a.c.Beat != nil {
		mux.HandleFunc("POST /api/heartbeat", a.heartbeat)
	}
	if a.c.Enlist != nil {
		mux.HandleFunc("POST /api/enlist", a.enlist)
	}
	return mux
}

func (a *API) viewer(r *http.Request) (Viewer, bool, error) {
	if a.c.Viewer == nil {
		return Viewer{}, false, nil
	}
	return a.c.Viewer(r)
}

// writeUnsure answers when we can't tell who's asking. It isn't a 401: the page
// takes that as signed out and stops, where after this it tries again.
func (a *API) writeUnsure(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		a.log.Warn("can't tell who's signed in", "err", err)
	}
	writeErr(w, http.StatusServiceUnavailable, "can't check your sign-in right now; try again in a moment")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// HeroView is a hero's sheet plus whether they're online now.
type HeroView struct {
	game.CharView
	Online bool `json:"online"`
}

func (a *API) heroView(ctx context.Context, key string) (HeroView, bool) {
	cv, ok := game.ReadChar(ctx, a.c.Store, key)
	if !ok {
		return HeroView{}, false
	}
	return HeroView{CharView: cv, Online: a.c.Game.IsOnline(key)}, true
}

// ownView is your own hero: the public sheet plus what's in your stash and what
// they could do where they are.
type ownView struct {
	HeroView
	Stash  []game.ItemView `json:"stash"`
	Offers []game.Offer    `json:"offers"`
	Party  *game.PartyNote `json:"party"` // null when there's nothing going on
}

func (a *API) ownView(ctx context.Context, key string) (ownView, bool) {
	h, ok := a.heroView(ctx, key)
	if !ok {
		return ownView{}, false
	}
	stash := game.ReadStash(ctx, a.c.Store, key)
	return ownView{HeroView: h, Stash: stash, Offers: game.ReadOffers(ctx, a.c.Store, key, stash), Party: a.c.Game.PartyNote(key)}, true
}

type meView struct {
	Account string   `json:"account"`
	Hero    *ownView `json:"hero"` // null: no hero in this world yet
	// Feed is this hero's own news and everyone's, newest first. Only /api/me and
	// /api/enlist have it.
	Feed []game.FeedEvent `json:"feed,omitempty"`
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	v, ok, err := a.viewer(r)
	if err != nil {
		a.writeUnsure(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return
	}
	a.writeMe(w, r, v.Account)
}

type guildAnswer struct {
	Guild  *game.OwnGuild   `json:"guild"`  // null: they're in none
	Guilds []game.GuildView `json:"guilds"` // to join, if so
}

// guild is the viewer's guild, or the ones there are if they haven't one.
func (a *API) guild(w http.ResponseWriter, r *http.Request) {
	v, ok, err := a.viewer(r)
	if err != nil {
		a.writeUnsure(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return
	}
	out := guildAnswer{Guilds: []game.GuildView{}}
	if out.Guild, err = game.ReadOwnGuild(r.Context(), a.c.Store, v.Account); err == nil && out.Guild == nil {
		var all []game.GuildView
		if all, err = game.ReadGuilds(r.Context(), a.c.Store); all != nil {
			out.Guilds = all
		}
	}
	if err != nil {
		a.unread(r, "guild", err)
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type partyAnswer struct {
	Party   *game.PartyView  `json:"party"`   // null: they're in none
	Parties []game.PartyView `json:"parties"` // still gathering, with room
}

// party is the viewer's hunting party, and the ones they could join.
func (a *API) party(w http.ResponseWriter, r *http.Request) {
	v, ok, err := a.viewer(r)
	if err != nil {
		a.writeUnsure(w, r, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return
	}
	mine, open := a.c.Game.Parties(v.Account)
	writeJSON(w, http.StatusOK, partyAnswer{Party: mine, Parties: open})
}

func (a *API) meView(r *http.Request, account string) meView {
	out := meView{Account: account}
	if h, ok := a.ownView(r.Context(), account); ok {
		out.Hero = &h
	}
	return out
}

// noHero looks again at a hero that couldn't be read. It's nil if there really
// isn't one, and an error if the store just didn't answer.
func (a *API) noHero(ctx context.Context, key string) error {
	_, has, err := game.ReadHeroLevel(ctx, a.c.Store, key)
	if has {
		return errors.New("the hero's there, but couldn't be read a moment ago")
	}
	return err
}

func (a *API) writeMe(w http.ResponseWriter, r *http.Request, account string) {
	view := a.meView(r, account)
	if view.Hero == nil {
		// Worth being sure of: the page tells you to make one.
		if err := a.noHero(r.Context(), account); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "can't read your hero right now; try again in a moment")
			return
		}
	} else {
		view.Feed, _ = game.ReadHeroFeed(r.Context(), a.c.Store, a.heroID(r.Context(), account), 30) // more comes on the stream
	}
	writeJSON(w, http.StatusOK, view)
}

// enlist makes the viewer's hero and answers like /api/me. Doing it twice is
// harmless.
func (a *API) enlist(w http.ResponseWriter, r *http.Request) {
	v, ok := a.poster(w, r)
	if !ok {
		return
	}
	a.c.Enlist(v.Account)
	a.writeMe(w, r, v.Account)
}

func (a *API) hero(w http.ResponseWriter, r *http.Request) {
	var h HeroView
	key, ok := game.HeroByID(r.Context(), a.c.Store, r.PathValue("key"))
	if ok {
		h, ok = a.heroView(r.Context(), key)
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such hero")
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (a *API) boards(w http.ResponseWriter, r *http.Request) {
	top, err := a.tops.get(r.Context(), func(ctx context.Context) ([]game.CharView, error) {
		return game.ReadLeaderboard(ctx, a.c.Store, boardSize)
	})
	if err != nil {
		a.unread(r, "boards", err)
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"levels": top})
}

type helpView struct {
	Groups     []game.HelpGroup `json:"groups"`         // what !rpg help lists
	Admin      game.HelpGroup   `json:"admin,omitzero"` // only the world's admins can use these; left out if it has none
	Classes    []game.ClassInfo `json:"classes"`
	Races      []game.RaceInfo  `json:"races"`
	Pets       []game.PetInfo   `json:"pets"`
	Alignments []string         `json:"alignments"`
	Affixes    []game.HelpItem  `json:"affixes"`
}

func (a *API) help(w http.ResponseWriter, _ *http.Request) {
	v := helpView{
		Groups:  game.CommandHelp(),
		Classes: game.Classes(), Races: game.Races(), Pets: game.Pets(),
		Alignments: game.Alignments(), Affixes: game.Affixes(),
	}
	if !a.c.NoAdmins {
		v.Admin = game.AdminHelp()
	}
	writeJSON(w, http.StatusOK, v)
}

type hallView struct {
	Boards []game.HallBoard `json:"boards"`
	Guilds []game.GuildView `json:"guilds"` // by their members' summed levels
}

func (a *API) hall(w http.ResponseWriter, r *http.Request) {
	boards, err := game.ReadHall(r.Context(), a.c.Store, hallSize)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	guilds, err := game.ReadGuilds(r.Context(), a.c.Store)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	if guilds == nil {
		guilds = []game.GuildView{}
	}
	writeJSON(w, http.StatusOK, hallView{Boards: boards, Guilds: guilds})
}

type bestiaryView struct {
	Seen    int                  `json:"seen"`
	Total   int                  `json:"total"`
	Entries []game.BestiaryEntry `json:"entries"` // nameless until someone slays one
}

func (a *API) bestiary(w http.ResponseWriter, r *http.Request) {
	entries, err := game.ReadBestiary(r.Context(), a.c.Store)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	out := bestiaryView{Total: len(entries), Entries: entries}
	for i := range entries {
		if entries[i].Kills > 0 {
			out.Seen++
		} else {
			entries[i].Name = "" // unmet: don't give it away
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type worldView struct {
	Map    game.WorldView      `json:"map"`
	Online []onlineData        `json:"online"`
	Boss   *game.WorldBossView `json:"boss"`
	Quest  *game.QuestView     `json:"quest"`
	Feed   []game.FeedEvent    `json:"feed"`
	LastID uint64              `json:"last_id"` // resume the stream from here

	Weather []game.WeatherView   `json:"weather"`          // the sky over each biome
	Event   *game.WorldEventView `json:"event"`            // the realm-wide modifier, if one's on
	Season  *game.SeasonView     `json:"season,omitempty"` // the time of year, when it's a special one
	Stream  *StreamInfo          `json:"stream,omitempty"` // where to watch, and whether it's live
}

func (a *API) world(w http.ResponseWriter, r *http.Request) {
	out, err := a.worlds.get(r.Context(), a.readWorld)
	if err != nil {
		a.unread(r, "world", err)
		writeErr(w, http.StatusInternalServerError, "store unavailable")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// unread logs why a snapshot couldn't be read, unless the viewer just left.
func (a *API) unread(r *http.Request, what string, err error) {
	if r.Context().Err() == nil {
		a.log.Warn("live: can't read a snapshot", "what", what, "err", err)
	}
}

func (a *API) readWorld(ctx context.Context) (worldView, error) {
	a.mu.Lock()
	last := a.seq // taken first: anything after this arrives on the stream
	a.mu.Unlock()
	m, err := game.ReadWorld(ctx, a.c.Store, mapLimit)
	if err != nil {
		return worldView{}, err
	}
	out := worldView{Map: m, LastID: last, Online: []onlineData{}}
	for _, k := range a.c.Game.Online() {
		out.Online = append(out.Online, a.online(ctx, k, true))
	}
	var errs [5]error
	out.Boss, errs[0] = game.ReadWorldBoss(ctx, a.c.Store)
	out.Quest, errs[1] = game.ReadQuest(ctx, a.c.Store)
	out.Feed, errs[2] = game.ReadFeed(ctx, a.c.Store, 30)
	out.Weather, errs[3] = game.ReadWeather(ctx, a.c.Store)
	out.Event, errs[4] = game.ReadWorldEvent(ctx, a.c.Store, time.Now().Unix())
	if err := errors.Join(errs[:]...); err != nil { // all or nothing: the page asks again
		return worldView{}, err
	}
	out.Season = a.c.Game.Season()
	if a.c.Stream != nil {
		info := a.c.Stream()
		out.Stream = &info
	}
	return out, nil
}

// clientIP is the address streams are counted against.
func (a *API) clientIP(r *http.Request) string {
	return ratelimit.ClientIP(r, a.c.TrustForwarded)
}

func lastEventID(r *http.Request) (uint64, bool) {
	s := r.Header.Get("Last-Event-ID")
	if s == "" {
		s = r.URL.Query().Get("last_id") // for a first connect resuming from /api/world
	}
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

var errTooMany = errors.New("too many streams")

// subscribe registers s and returns the public frames it missed since last.
// reset is true when last is older than the ring or not ours: the client should
// refetch.
func (a *API) subscribe(s *sub, last uint64, resume bool) (missed []frame, reset bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, false, errClosed
	}
	perSession, perIP := 0, 0
	for o := range a.subs {
		if s.session != "" && o.session == s.session {
			perSession++
		}
		if o.ip == s.ip {
			perIP++
		}
	}
	if perSession >= a.c.MaxPerSession || perIP >= a.c.MaxPerIP {
		return nil, false, errTooMany
	}
	a.subs[s] = struct{}{}
	if !resume || last == a.seq {
		return nil, false, nil
	}
	// An id ahead of ours isn't one we sent: the clock went back over a restart.
	if last > a.seq || len(a.ring) == 0 || last+1 < a.ring[0].id {
		return nil, true, nil
	}
	for _, f := range a.ring {
		if f.id > last {
			missed = append(missed, f)
		}
	}
	return missed, false, nil
}

func (a *API) unsubscribe(s *sub) {
	a.mu.Lock()
	delete(a.subs, s)
	a.mu.Unlock()
}

func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	s := &sub{ip: a.clientIP(r), ch: make(chan frame, a.c.Buffer), gone: make(chan struct{})}
	v, ok, err := a.viewer(r)
	if err != nil {
		a.writeUnsure(w, r, err)
		return
	}
	if ok {
		s.hero, s.session = v.Account, v.Session
	}
	last, resume := lastEventID(r)
	missed, reset, err := a.subscribe(s, last, resume)
	if errors.Is(err, errClosed) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	defer a.unsubscribe(s)
	if v, _, err := a.viewer(r); err != nil {
		a.writeUnsure(w, r, err)
		return
	} else if v.Account != s.hero {
		return // unlinked since we asked, maybe too soon for Drop to see this stream
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	write := func(f frame) error {
		_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := writeFrame(w, f); err != nil {
			return err
		}
		return rc.Flush()
	}
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}
	if reset {
		a.mu.Lock()
		id := a.seq
		a.mu.Unlock()
		if write(frame{id: id, event: "reset", data: []byte("{}")}) != nil {
			return
		}
	}
	for _, f := range missed {
		if write(f) != nil {
			return
		}
	}
	if s.hero != "" {
		if f, ok := a.heroFrame(r.Context(), s.hero); ok {
			a.mu.Lock()
			f.id = a.seq
			a.mu.Unlock()
			if write(f) != nil {
				return
			}
		}
	}
	if rc.Flush() != nil {
		return
	}

	ping := time.NewTicker(a.c.Ping)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.gone:
			return // the client reconnects with Last-Event-ID
		case f := <-s.ch:
			if write(f) != nil {
				return
			}
		case <-ping.C:
			_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := fmt.Fprint(w, "event: ping\ndata: {}\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

func writeFrame(w http.ResponseWriter, f frame) error {
	_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", f.id, f.event, f.data)
	return err
}
