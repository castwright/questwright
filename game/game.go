// Package game is questwright's idle RPG. Today it plays by the classic IRC
// rules: you advance by being present and QUIET in a channel — every tick you
// idle, you move toward the next level; talking or leaving sets you back. State
// lives in a store.Store, so a hero persists across restarts and is shared by
// every process on the same store. Players opt in with !rpg.
package game

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/event"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// itemSlots are the 10 equipment slots (idlerpg.net). Each holds a level; the sum
// is the character's power, used by battles. Stored as "item:<slot>" sheet fields.
var itemSlots = []string{"ring", "amulet", "charm", "weapon", "helm", "tunic", "gloves", "leggings", "shield", "boots"}

func itemField(slot string) string { return "item:" + slot }

const (
	growth      = 1.16           // time-to-level multiplier per level
	ttlCap      = 30 * 24 * 3600 // never make a single level take more than 30 days
	talkCharCap = 40             // a single message's character contribution is capped here
)

// player is who's currently online (present + enrolled), where to announce, and
// the canonical character key (an account if linked, else the network identity).
type player struct {
	network string
	nick    string
	channel string
	key     string // resolved character key (state is stored under this)
	web     bool   // here through an open game tab; network and channel are where to announce

	seenAs, account string // who they came online as, which a rename doesn't change
}

// String is the hero's nick, so announcements can take a player for %s.
func (p player) String() string { return p.nick }

// Resolver maps a sender's (network, account, nick) to their canonical player key
// — the account/identity system, so a linked person is one character everywhere.
// It returns "" when it can't tell right now, and then the game does nothing.
type Resolver func(network, account, nick string) string

// Manager runs the game for one bot.
type Manager struct {
	store    store.Store
	sheets   *heroStore // the same one: every write goes through it
	out      chat.Sender
	resolve  Resolver
	log      *slog.Logger
	interval time.Duration
	baseTTL  time.Duration

	questInterval time.Duration
	questDuration time.Duration
	now           func() time.Time // injectable clock (quest deadlines); time.Now in prod

	loadErr error // why New couldn't read the saved world, nil when it could

	authz    func(chat.Message) bool // is the sender a bot admin? (nil = no admin verbs)
	paused   atomic.Bool             // when set, Tick freezes the whole game
	pausedAt atomic.Int64            // when that was, in unix seconds; 0 when it isn't

	mu      sync.Mutex
	online  map[string]player    // SharedNicks.Key, or webEntry -> online player
	sparred map[string]time.Time // hero -> their last duel from the page

	gifts map[[2]string][]time.Time // from the page, giver and receiver, under mu

	pmu       sync.Mutex
	parties   []*party                // see party.go
	asks      map[[2]string]time.Time // who asked whom along, and when
	partySave sync.Mutex

	qmu sync.Mutex
	// questSave is held while the quest is written to the store, so saves don't overlap.
	questSave sync.Mutex
	quest     *quest // the active quest, nil when none

	bossSave sync.Mutex // held while the boss is written to the store, as questSave is
	bmu      sync.Mutex
	boss     *worldBoss // the active world-boss raid, nil when none

	emu    sync.Mutex
	wevent *worldEvent // the active realm-wide world event, nil when none

	wmu     sync.Mutex
	weather *weatherState // per-biome sky, rotated periodically

	gmu    sync.Mutex
	guilds *guildBook // every guild in the realm
	bookMu sync.Mutex // held to save them, so saves land in order. Take it before gmu

	// smu is held to spend a hero's gold or potions, change their items or level,
	// or wipe them, from looking at what they have until it's all written. Two
	// linked chats can send one hero's commands at once, and a tick hands out loot
	// meanwhile. Take it before gmu, and don't say anything while holding it.
	smu sync.Mutex

	// fmu is held to add a feat to the ones a hero has. Feats are earned all over,
	// so take it last, and take nothing else while holding it.
	fmu sync.Mutex

	amu          sync.Mutex
	arrivals     []string             // heroes who came online and chat hasn't heard about
	arrivalsTold map[string]time.Time // channel -> its last arrival line; only Tick touches it

	// tickWorkers overrides how many heroes a big tick works on at once (0 is
	// the default, tickWorkers; 1 is one at a time).
	tickWorkers int

	rmu sync.Mutex
	rng *rand.Rand

	guide string // where the full command guide is, "" when unknown

	rules    Ruleset  // what chatting, leaving and stream events do in this world
	announce Announce // how much it says in chat unprompted

	pub pubHook // structured events for the live API

	shared   presence.SharedNicks               // networks where a nick isn't enough to tell people apart
	needsTab func(network, channel string) bool // chats that don't put a hero online by themselves
	plays    func(key string) bool              // whether someone with no hero here already plays; see SetPlays

	streams func(network, channel string) string // whose stream a channel is, nil when they're all one
	stays   map[stay]time.Time                   // since when, zero once it's been counted; see wanderTick
}

// Manager is the presence sink for its world.
var _ presence.Sink = (*Manager)(nil)

// New builds a Manager. interval is the tick period; baseTTL is the level 0→1 time.
// questInterval/questDuration tune the quest cadence (zero → sane defaults).
// resolve maps senders to canonical player keys (cross-network when linked).
//
// One Manager runs one world: pass store.Scoped(base, world) so its heroes and
// singletons (quest, boss, weather, guilds) live under that world's prefix.
func New(store store.Store, out chat.Sender, resolve Resolver, interval, baseTTL, questInterval, questDuration time.Duration, log *slog.Logger) *Manager {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if baseTTL <= 0 {
		baseTTL = 10 * time.Minute
	}
	if questInterval <= 0 {
		questInterval = defaultQuestInterval
	}
	if questDuration <= 0 {
		questDuration = defaultQuestDuration
	}
	if resolve == nil {
		resolve = func(network, _, nick string) string { return strings.ToLower(network) + "|" + strings.ToLower(nick) }
	}
	sheets := &heroStore{Store: store}
	m := &Manager{
		store: sheets, sheets: sheets, out: out, resolve: resolve, log: log,
		interval: interval, baseTTL: baseTTL,
		questInterval: questInterval, questDuration: questDuration,
		now:          time.Now,
		online:       map[string]player{},
		rng:          rand.New(rand.NewSource(time.Now().UnixNano())),
		arrivalsTold: map[string]time.Time{},
		rules:        Classic{},
	}
	m.loadErr = m.load(context.Background())
	return m
}

// load picks up what the last run saved, stopping at the first thing it can't
// read.
func (m *Manager) load(ctx context.Context) error {
	for _, f := range []func(context.Context) error{
		m.loadHeroIDs, m.loadGuilds, m.loadQuest, m.loadParties, m.loadBoss, m.loadWorldEvent, m.loadWeather, m.loadPause,
	} {
		if err := f(ctx); err != nil {
			return err
		}
	}
	return nil
}

// LoadErr is why New couldn't read the saved world, or nil. Don't run a Manager
// that has one: it's missing whatever it couldn't read.
func (m *Manager) LoadErr() error { return m.loadErr }

// roll returns a value in [0,n). Guarded so battles/events can roll concurrently.
func (m *Manager) roll(n int) int {
	if n <= 0 {
		return 0
	}
	m.rmu.Lock()
	defer m.rmu.Unlock()
	return m.rng.Intn(n)
}

// Interval is how often the caller should invoke Tick.
func (m *Manager) Interval() time.Duration { return m.interval }

// SetAuthz wires an admin-authorization predicate, enabling the privileged !rpg
// verbs (pause/resume/push/hog). Without it those commands are inert.
func (m *Manager) SetAuthz(fn func(chat.Message) bool) { m.authz = fn }

// SetGuide sets the link !rpg help gives for the full guide. Without one it says
// where to look.
func (m *Manager) SetGuide(url string) { m.guide = url }

// follow is where a new hero can watch their story, for a world that doesn't tell
// it in chat.
func (m *Manager) follow() string {
	if m.announce == AnnounceAll || m.guide == "" {
		return ""
	}
	return " follow along → " + strings.TrimSuffix(m.guide, "#help")
}

// authorized reports whether the sender may run privileged !rpg commands.
func (m *Manager) authorized(msg chat.Message) bool {
	return m.authz != nil && m.authz(msg)
}

// sheetKey/boardKey are keyed by the resolved player key (account or identity),
// so linked players share one character + one global leaderboard across networks.
func sheetKey(player string) string { return "rpg:p:" + player }
func boardKey() string              { return "rpg:lvl" }

// Handle processes a channel message: !rpg commands, and a talk-penalty for
// anyone currently in the game. Returns true only when it consumed a !rpg command.
func (m *Manager) Handle(msg chat.Message) bool {
	if msg.Private || msg.Text == "" {
		return false
	}
	fields := strings.Fields(msg.Text)
	if len(fields) == 0 {
		return false // nothing but spaces
	}
	if strings.ToLower(fields[0]) == "!rpg" {
		m.command(msg, fields)
		return true
	}
	// The ruleset prices talking. In classic it's the cardinal sin: a penalty,
	// sent privately so it doesn't spam the channel, and a ruined quest. In a
	// stream world it's free, or earns a small capped bonus.
	if p, ok := m.speaker(msg); ok {
		ctx := context.Background()
		delta, fails := m.rules.OnChat(m.hero(ctx, p), int64(len(msg.Text)))
		if delta != 0 {
			_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", delta)
		}
		if delta > 0 {
			m.notify(msg.Network, msg.Nick, fmt.Sprintf("🤐 quiet — you broke the silence; +%s added to your next level.", dur(delta)))
		}
		if fails {
			m.questViolation(ctx, p.key, "spoke up")
		}
	}
	return false
}

// notify sends a private message to a nick — a true IRC NOTICE when the transport
// supports one (classic IdleRPG behaviour), else a plain private message.
func (m *Manager) notify(network, nick, text string) {
	if n, ok := m.out.(chat.Noticer); ok {
		n.Notice(network, nick, text)
		return
	}
	m.out.Say(network, nick, text)
}

func (m *Manager) command(msg chat.Message, fields []string) {
	const unreachable = "the realm is unreachable right now."
	if m.resolve(msg.Network, msg.Account, msg.Nick) == "" {
		m.out.Say(msg.Network, msg.Channel, unreachable)
		return
	}
	if len(fields) >= 2 {
		say := func(line string) { m.out.Say(msg.Network, msg.Channel, line) }
		third := ""
		if len(fields) >= 3 {
			third = fields[2]
		}
		switch strings.ToLower(fields[1]) {
		case "top":
			arg := ""
			if len(fields) >= 3 {
				arg = fields[2]
			}
			m.out.Say(msg.Network, msg.Channel, m.topBoard(arg))
			return
		case "items", "gear":
			m.out.Say(msg.Network, msg.Channel, m.items(msg))
			return
		case "stash":
			m.stash(msg, fields)
			return
		case "toss":
			p := m.asker(msg)
			say(m.toss(p.nick, p.key, fields[2:]))
			return
		case "equip":
			m.equip(msg, fields)
			return
		case "align":
			say(m.setAlign(m.asker(msg), fields[2:]))
			return
		case "class":
			say(m.setClass(m.asker(msg), third))
			return
		case "race":
			say(m.setRace(m.asker(msg), third))
			return
		case "help", "commands", "?":
			m.help(msg)
			return
		case "info":
			m.out.Say(msg.Network, msg.Channel, m.info())
			return
		case "who", "online":
			m.out.Say(msg.Network, msg.Channel, m.who(msg))
			return
		case "weather", "sky":
			m.out.Say(msg.Network, msg.Channel, m.weatherStatus())
			return
		case "bestiary", "collection":
			m.out.Say(msg.Network, msg.Channel, m.bestiaryStatus(msg, fields))
			return
		case "dungeon", "delve":
			m.out.Say(msg.Network, msg.Channel, m.dungeonStatus(msg))
			return
		case "guild":
			if out := m.guildCmd(msg, fields); out != "" {
				m.out.Say(msg.Network, msg.Channel, out)
			}
			return
		case "party", "hunt":
			p := m.asker(msg)
			say(m.partyDo(p, fields[2:], func(name string) (string, string) {
				switch keys := m.named(context.Background(), msg.Network, name); len(keys) {
				case 0:
					return "", name + " isn't playing."
				case 1:
					return keys[0], ""
				}
				return "", "more than one hero goes by " + name + ". pick them on the game's page instead."
			}))
			return
		case "guilds":
			m.out.Say(msg.Network, msg.Channel, m.guildBoard())
			return
		case "quest":
			m.out.Say(msg.Network, msg.Channel, m.questStatus())
			return
		case "status":
			m.out.Say(msg.Network, msg.Channel, m.status(msg, fields))
			return
		case "sheet", "stats":
			m.out.Say(msg.Network, msg.Channel, m.sheet(msg, fields))
			return
		case "travel":
			say(m.setTravel(m.asker(msg), strings.Join(fields[2:], " ")))
			return
		case "town", "where":
			m.out.Say(msg.Network, msg.Channel, m.townStatus(msg))
			return
		case "pet", "companion":
			m.out.Say(msg.Network, msg.Channel, m.petStatus(msg, fields))
			return
		case "mount", "steed":
			m.out.Say(msg.Network, msg.Channel, m.mountStatus(msg))
			return
		case "duel", "spar":
			m.duel(msg, fields)
			return
		case "give", "gift":
			m.give(msg, fields)
			return
		case "quaff", "drink":
			say(m.quaff(m.asker(msg)))
			return
		case "feats", "achievements":
			m.out.Say(msg.Network, msg.Channel, m.featsStatus(msg, fields))
			return
		case "rest":
			say(m.rest(m.asker(msg)))
			return
		case "shop":
			say(m.shop(m.asker(msg)))
			return
		case "buy":
			say(m.buy(m.asker(msg), third))
			return
		case "enchant":
			say(m.enchant(m.asker(msg), third))
			return
		case "revive":
			say(m.revive(m.asker(msg)))
			return
		case "bless":
			say(m.bless(m.asker(msg)))
			return
		case "rebirth", "ascend", "prestige":
			m.rebirth(msg)
			return
		case "pause", "resume", "push", "hog", "reset", "setlevel", "gold", "raid":
			m.adminVerb(msg, fields)
			return
		}
	}
	ctx := context.Background()
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	if pkey == "" { // it worked a moment ago
		m.out.Say(msg.Network, msg.Channel, unreachable)
		return
	}
	key := sheetKey(pkey)
	sheet, err := m.store.HGetAll(ctx, key)
	if err != nil {
		m.log.Warn("idlerpg read failed", "err", err)
		m.out.Say(msg.Network, msg.Channel, unreachable)
		return
	}
	if _, enrolled := sheet["level"]; !enrolled {
		m.enroll(ctx, pkey)
		m.markArrived(ctx, pkey) // the welcome says it
		m.setOnline(msg.Network, msg.Nick, msg.Account, msg.Channel, pkey)
		welcome := m.rules.Welcome(msg.Nick)
		if !m.IsOnline(pkey) {
			welcome += " it's resting until you're watching a live stream."
		}
		m.out.Say(msg.Network, msg.Channel, welcome+m.follow())
		return
	}
	m.setOnline(msg.Network, msg.Nick, msg.Account, msg.Channel, pkey)
	note := m.rules.StatusNote()
	if !m.IsOnline(pkey) { // chat doesn't count here, or not now: see RequireTab
		note = "resting until you're watching a live stream."
	}
	m.out.Say(msg.Network, msg.Channel, fmt.Sprintf("%s — level %d, %s to the next. (%s)",
		m.charLine(ctx, msg.Nick, pkey, sheet), sheet["level"], dur(sheet["ttl"]), note))
}

// charDesc builds a character's title, e.g. "evil dwarf fighter" — alignment, then
// race, then class, skipping any that are unset.
func (m *Manager) charDesc(ctx context.Context, pkey string, sheet map[string]int64) string {
	desc := fullAlign(sheet["law"], sheet["align"])
	if race, _ := m.store.GetStr(ctx, raceKey(pkey)); race != "" {
		desc += " " + race
	}
	if class, _ := m.store.GetStr(ctx, classKey(pkey)); class != "" {
		desc += " " + class
	}
	return desc
}

func classKey(player string) string { return "rpg:class:" + player }

func alignName(v int64) string {
	switch v {
	case 1:
		return "good"
	case 2:
		return "evil"
	default:
		return "neutral"
	}
}

// setAlign sets a hero's alignment, from one word or two: good fights at +11%
// power, evil crits twice as often, neutral is baseline.
func (m *Manager) setAlign(p player, words []string) string {
	const usage = "usage: !rpg align <good|neutral|evil>, or <lawful|neutral|chaotic> <good|neutral|evil>"
	if len(words) == 0 {
		return usage
	}
	ctx := context.Background()
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key)); len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	if len(words) >= 2 { // two axes: <ethic> <moral>
		law, lok := parseEthic(words[0])
		moral, mok := parseMoral(words[1])
		if !lok || !mok {
			return usage
		}
		_ = m.store.HSet(ctx, sheetKey(p.key), "law", law)
		_ = m.store.HSet(ctx, sheetKey(p.key), "align", moral)
	} else if moral, ok := parseMoral(words[0]); ok { // single moral word (back-compat)
		_ = m.store.HSet(ctx, sheetKey(p.key), "align", moral)
	} else if law, ok := parseEthic(words[0]); ok { // single ethical word
		_ = m.store.HSet(ctx, sheetKey(p.key), "law", law)
	} else {
		return usage
	}
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	return p.nick + " is now " + fullAlign(sheet["law"], sheet["align"]) + "."
}

// setClass sets a hero's class. They can change it any time.
func (m *Manager) setClass(p player, name string) string {
	if name == "" {
		return "usage: !rpg class <" + strings.Join(classNames(), "|") + ">"
	}
	c, ok := classOf(name)
	if !ok {
		return "no such class. pick one: " + strings.Join(classNames(), ", ")
	}
	ctx := context.Background()
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key)); len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	_ = m.store.SetStr(ctx, classKey(p.key), c.Name)
	return fmt.Sprintf("%s is now a %s — %s. ability: %s (%s).", p.nick, c.Name, c.Blurb, c.Ability, c.AbilDsc)
}

// setRace chooses a hero's race once, baking its ability bonuses permanently into
// the rolled scores.
func (m *Manager) setRace(p player, name string) string {
	if name == "" {
		return "usage: !rpg race <" + strings.Join(raceNames(), "|") + ">"
	}
	r, ok := raceOf(name)
	if !ok {
		return "no such race. pick one: " + strings.Join(raceNames(), ", ")
	}
	return m.beBorn(p.nick, p.key, r)
}

func (m *Manager) beBorn(nick, pkey string, r raceDef) string {
	m.smu.Lock() // two linked chats asking at once would both get the bonus
	defer m.smu.Unlock()
	ctx := context.Background()
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey)); len(sheet) == 0 {
		return "you're not playing. !rpg to start the grind."
	}
	cur, err := m.store.GetStr(ctx, raceKey(pkey))
	if err != nil {
		return notSaved
	}
	if cur != "" {
		return "your heritage is already set — you can't change your blood."
	}
	m.ensureAbilities(ctx, pkey) // make sure base scores exist before adding bonuses
	c := m.change()
	for field, bonus := range r.Mods {
		c.add(ctx, pkey, field, bonus)
	}
	c.text(ctx, raceKey(pkey), r.Name)
	if m.undone(ctx, c) {
		return notSaved
	}
	return nick + " is now " + article(r.Name) + " " + r.Name + " — " + r.Blurb + ". (stats adjusted)"
}

// article returns "an" before a vowel-ish word, else "a".
func article(s string) string {
	if s == "" {
		return "a"
	}
	if strings.ContainsRune("aeiou", rune(s[0])) {
		return "an"
	}
	return "a"
}

func (m *Manager) leaderboard() string {
	ctx := context.Background()
	top, err := m.store.ZTop(ctx, boardKey(), 5)
	if err != nil {
		return "the realm is unreachable right now."
	}
	if len(top) == 0 {
		return "no idlers yet. !rpg to begin the grind."
	}
	parts := make([]string, 0, len(top))
	for _, e := range top {
		parts = append(parts, fmt.Sprintf("%s (lvl %d)", HeroName(ctx, m.store, e.Member), e.Score))
	}
	return "top idlers: " + strings.Join(parts, ", ")
}

// info renders a one-line realm summary: how many idlers are online, who's on
// top, and whether a quest is afoot.
func (m *Manager) info() string {
	m.mu.Lock()
	online := len(m.rosterLocked())
	m.mu.Unlock()

	lead := "nobody yet"
	if top, err := m.store.ZTop(context.Background(), boardKey(), 1); err == nil && len(top) > 0 {
		lead = fmt.Sprintf("%s (lvl %d)", HeroName(context.Background(), m.store, top[0].Member), top[0].Score)
	}

	quest := "no quest underway"
	m.qmu.Lock()
	if q := m.quest; q != nil {
		left := q.Deadline - m.now().Unix()
		quest = fmt.Sprintf("a quest is underway — %d on it, %s left", len(q.Members), dur(left))
	}
	m.qmu.Unlock()

	wev := ""
	m.emu.Lock()
	if e := m.wevent; e != nil {
		wev = fmt.Sprintf(" · 🌕 %s — %s (%s left)", e.Name, e.Desc, dur(e.Deadline-m.now().Unix()))
	}
	m.emu.Unlock()

	season := ""
	if s := m.Season(); s != nil {
		season = fmt.Sprintf(" · ❄️ %s — %s", s.Name, s.Desc)
	}

	raid := ""
	m.bmu.Lock()
	if b := m.boss; b != nil {
		pct := int64(0)
		if b.MaxHP > 0 && b.HP > 0 {
			pct = b.HP * 100 / b.MaxHP
		}
		raid = fmt.Sprintf(" · 🐲 WORLD BOSS: %s at %d%% HP — to arms!", b.Name, pct)
	}
	m.bmu.Unlock()

	page := "."
	if m.guide != "" {
		page = " · " + strings.TrimSuffix(m.guide, "#help") // nothing after it, or chat makes it part of the link
	}
	return fmt.Sprintf("the realm: %d idling now · top idler %s · %s%s%s%s%s", online, lead, quest, season, wev, raid, page)
}

// questStatus describes the active quest, or says there isn't one.
func (m *Manager) questStatus() string {
	m.qmu.Lock()
	if m.quest == nil {
		m.qmu.Unlock()
		return "no quest underway. keep idling — the gods call the worthy when they please."
	}
	now := *m.quest // a tick may change it while we describe it; its party never does
	m.qmu.Unlock()
	q := &now
	_, risk := m.rules.QuestRisk(q.Kind)
	if q.Kind == "hunt" {
		left := q.Deadline - m.now().Unix()
		return fmt.Sprintf("🏹 hunt in progress: %s must slay %d foes — %d down, %s left.%s",
			strings.Join(questNicks(q), ", "), q.Target, q.Progress, dur(left), risk)
	}
	if q.Kind == "map" {
		return fmt.Sprintf("🗺️ map quest in progress: %s journey to %s (leg %d of 2).%s",
			strings.Join(questNicks(q), ", "), q.Desc, q.Stage+1, risk)
	}
	left := q.Deadline - m.now().Unix()
	return fmt.Sprintf("⚔️ quest in progress: %s must %s. %s remaining%s",
		strings.Join(questNicks(q), ", "), q.Desc, dur(left), risk)
}

// status reports a player's sheet — the sender's own, or a named other's.
func (m *Manager) status(msg chat.Message, fields []string) string {
	ctx := context.Background()
	name := msg.Nick
	var pkey string
	if len(fields) >= 3 {
		name = fields[2]
		pkey = m.lookup(ctx, msg.Network, name) // a named other
	} else {
		pkey = m.resolve(msg.Network, msg.Account, msg.Nick) // self
	}
	sheet, err := m.store.HGetAll(ctx, sheetKey(pkey))
	if err != nil {
		return "the realm is unreachable right now."
	}
	if _, ok := sheet["level"]; !ok {
		return name + " isn't playing. !rpg to start the grind."
	}
	return fmt.Sprintf("%s — level %d, %s to the next · power %d.",
		m.charLine(ctx, name, pkey, sheet), sheet["level"], dur(sheet["ttl"]), itemSum(sheet))
}

// sheet renders a character's D&D ability block — the sender's own or a named
// other's. Lazily rolls scores for characters created before abilities existed.
func (m *Manager) sheet(msg chat.Message, fields []string) string {
	ctx := context.Background()
	name := msg.Nick
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	if len(fields) >= 3 {
		name = fields[2]
		pkey = m.lookup(ctx, msg.Network, name)
	}
	if s, _ := m.store.HGetAll(ctx, sheetKey(pkey)); len(s) == 0 {
		return name + " isn't playing. !rpg to start the grind."
	}
	m.ensureAbilities(ctx, pkey)
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	class, _ := m.store.GetStr(ctx, classKey(pkey))
	abil := ""
	if c, ok := classOf(class); ok {
		abil = " · " + c.Ability
	}
	pots := ""
	if sheet["pots"] > 0 {
		pots = fmt.Sprintf(" · %d🧪", sheet["pots"])
	}
	hp := fmt.Sprintf("%d/%d", curHP(sheet, class), maxHP(sheet, class))
	if poisoned(sheet) {
		hp += "☠️"
	}
	if blessed(sheet) {
		hp += "🕊️"
	}
	return fmt.Sprintf("%s (lvl %d) — HP %s · %dg · %d kills%s%s · %s",
		m.charLine(ctx, name, pkey, sheet), sheet["level"], hp,
		sheet["gold"], sheet["kills"], pots, abil, abilityLine(sheet))
}

// adminVerb handles the privileged !rpg commands (pause/resume/push/hog). They are
// gated by the authz hook, so a non-admin just gets a brush-off.
func (m *Manager) adminVerb(msg chat.Message, fields []string) {
	if !m.authorized(msg) {
		m.out.Say(msg.Network, msg.Channel, "the gods do not heed you.")
		return
	}
	ctx := context.Background()
	switch strings.ToLower(fields[1]) {
	case "pause":
		m.pausedAt.CompareAndSwap(0, m.now().Unix())
		m.paused.Store(true)
		m.savePause(ctx)
		m.out.Say(msg.Network, msg.Channel, "⏸ the realm freezes — idling is suspended.")
	case "resume":
		if at := m.pausedAt.Swap(0); at != 0 && m.rules.Name() == "stream" {
			m.putOff(ctx, m.now().Unix()-at)
		}
		m.paused.Store(false)
		m.savePause(ctx)
		m.out.Say(msg.Network, msg.Channel, "▶ the realm stirs back to life. idle on.")
	case "push":
		// !rpg push <name> <seconds> — move a player's clock (negative = forward).
		if len(fields) < 4 {
			m.out.Say(msg.Network, msg.Channel, "usage: !rpg push <name> <seconds> (negative = toward the next level)")
			return
		}
		secs, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			m.out.Say(msg.Network, msg.Channel, "that's not a number of seconds.")
			return
		}
		pkey, ok := m.lookupOne(ctx, msg, fields[2])
		if !ok {
			return
		}
		_, _ = m.store.HIncr(ctx, sheetKey(pkey), "ttl", secs)
		dir := "toward"
		if secs > 0 {
			dir = "away from"
		}
		m.out.Say(msg.Network, msg.Channel, fmt.Sprintf("✋ the gods shove %s %s %s the next level.", fields[2], dur(abs64(secs)), dir))
	case "hog":
		// !rpg hog [name] — invoke the Hand of God on a named player or a random one.
		var p player
		ok := false
		if len(fields) >= 3 {
			pkey, found := m.lookupOne(ctx, msg, fields[2])
			if !found {
				return
			}
			p, ok = player{network: msg.Network, nick: fields[2], channel: msg.Channel, key: pkey}, true
		} else {
			p, ok = m.randomOnline()
		}
		if !ok {
			m.out.Say(msg.Network, msg.Channel, "there's no one for the Hand of God to find.")
			return
		}
		m.handOfGodAs(ctx, p, m.answer)

	case "raid":
		// !rpg raid — summon a world boss on demand (for an event, or to test).
		m.bmu.Lock()
		active := m.boss != nil
		m.bmu.Unlock()
		if active {
			m.out.Say(msg.Network, msg.Channel, "a world boss already stalks the realm.")
			return
		}
		if !m.spawnRaidBoss(ctx, msg.Network, msg.Channel, 0, m.answer) {
			m.out.Say(msg.Network, msg.Channel, "no boss will rise for an empty realm. try again when someone's online.")
		}

	case "reset":
		// !rpg reset <name>  — wipe one character.
		// !rpg reset all yes — wipe the entire realm.
		if len(fields) < 3 {
			m.out.Say(msg.Network, msg.Channel, "usage: !rpg reset <name>, or !rpg reset all yes")
			return
		}
		if strings.EqualFold(fields[2], "all") {
			if len(fields) < 4 || strings.ToLower(fields[3]) != "yes" {
				m.out.Say(msg.Network, msg.Channel, "this wipes EVERY character and the active quest. confirm with: !rpg reset all yes")
				return
			}
			everyone := m.entries()
			n := m.wipeAll(ctx)
			m.tellWiped(msg, everyone, n)
			return
		}
		pkey, ok := m.lookupOne(ctx, msg, fields[2])
		if !ok {
			return
		}
		m.wipeChar(ctx, pkey)
		m.out.Say(msg.Network, msg.Channel, fields[2]+"'s character has been erased.")

	case "setlevel":
		if len(fields) < 4 {
			m.out.Say(msg.Network, msg.Channel, "usage: !rpg setlevel <name> <level>")
			return
		}
		lvl, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || lvl < 0 {
			m.out.Say(msg.Network, msg.Channel, "level must be a non-negative number.")
			return
		}
		pkey, ok := m.lookupOne(ctx, msg, fields[2])
		if !ok {
			return
		}
		m.setLevel(ctx, pkey, lvl)
		m.out.Say(msg.Network, msg.Channel, fmt.Sprintf("✨ %s is now level %d.", fields[2], lvl))

	case "gold":
		if len(fields) < 4 {
			m.out.Say(msg.Network, msg.Channel, "usage: !rpg gold <name> <amount> (negative to remove)")
			return
		}
		amt, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			m.out.Say(msg.Network, msg.Channel, "that's not an amount of gold.")
			return
		}
		pkey, ok := m.lookupOne(ctx, msg, fields[2])
		if !ok {
			return
		}
		now := m.adjustGold(ctx, pkey, amt)
		m.out.Say(msg.Network, msg.Channel, fmt.Sprintf("💰 %s now has %dg.", fields[2], now))
	}
}

func pauseKey() string { return "rpg:paused" }

// savePause keeps a pause through a restart. classic forgets it, as it always has.
func (m *Manager) savePause(ctx context.Context) {
	var err error
	if at := m.pausedAt.Load(); at != 0 && m.rules.Name() == "stream" {
		err = m.store.SetStr(ctx, pauseKey(), strconv.FormatInt(at, 10))
	} else {
		err = m.store.Del(ctx, pauseKey())
	}
	if err != nil {
		m.log.Warn("couldn't save whether the game is paused; a restart may change it", "err", err)
	}
}

// loadPause picks a pause up where the last run left it.
func (m *Manager) loadPause(ctx context.Context) error {
	blob, err := m.store.GetStr(ctx, pauseKey())
	if err != nil || blob == "" {
		return err
	}
	if at, err := strconv.ParseInt(blob, 10, 64); err == nil && at > 0 {
		m.pausedAt.Store(at)
		m.paused.Store(true)
		m.log.Info("the game is still paused; !rpg resume starts it again")
	}
	return nil
}

// putOff moves everything that's on a clock back by secs, the length of a pause.
func (m *Manager) putOff(ctx context.Context, secs int64) {
	m.bmu.Lock()
	boss := m.boss != nil
	if boss {
		m.boss.Deadline += secs
	}
	m.bmu.Unlock()
	if boss {
		m.saveBoss(ctx)
	}

	m.qmu.Lock()
	if m.quest != nil {
		m.quest.Deadline += secs
	}
	m.qmu.Unlock()
	m.saveQuest(ctx)
	m.putOffHunts(ctx, secs)

	m.gmu.Lock()
	raids := false
	for _, g := range m.book().Guilds {
		if g.Raid != nil {
			g.Raid.Deadline += secs
			raids = true
		}
	}
	m.gmu.Unlock()
	if raids {
		m.saveGuilds(ctx)
	}

	// These two are read without their locks once somebody has them, so they're
	// replaced, not changed.
	m.emu.Lock()
	var ev *worldEvent
	if m.wevent != nil {
		later := *m.wevent
		later.Deadline += secs
		ev, m.wevent = &later, &later
	}
	m.emu.Unlock()
	if ev != nil {
		m.saveWorldEvent(ctx, ev)
	}
	m.wmu.Lock()
	var sky *weatherState
	if m.weather != nil {
		later := *m.weather
		later.Deadline += secs
		sky, m.weather = &later, &later
	}
	m.wmu.Unlock()
	if sky != nil {
		m.saveWeather(ctx, sky)
	}
}

// setLevel puts a hero at the start of a level.
func (m *Manager) setLevel(ctx context.Context, key string, level int64) {
	m.smu.Lock()
	defer m.smu.Unlock()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	_, _ = m.store.ZIncr(ctx, boardKey(), key, level-sheet["level"]) // keep the board in sync
	_ = m.store.HSet(ctx, sheetKey(key), "level", level)
	_ = m.store.HSet(ctx, sheetKey(key), "ttl", m.ttlForReb(level, sheet["reb"]))
	if level < sheet["level"] {
		m.freshen(ctx, key)
	}
}

// adjustGold adds amt to a hero's gold, or takes what there is of it, and
// returns what they have now.
func (m *Manager) adjustGold(ctx context.Context, key string, amt int64) int64 {
	m.smu.Lock()
	defer m.smu.Unlock()
	now, _ := m.store.HIncr(ctx, sheetKey(key), "gold", amt)
	if now < 0 { // back up to nothing, on top of whatever a tick is adding
		now, _ = m.store.HIncr(ctx, sheetKey(key), "gold", -now)
	}
	return max(now, 0)
}

// wipeChar erases a single character: everything kept under its key, its place
// on the leaderboard and in its guild, plus any online presence.
func (m *Manager) wipeChar(ctx context.Context, key string) {
	m.smu.Lock() // or what they're in the middle of buying outlives them
	m.eraseHero(ctx, key)
	m.dropFromGuild(ctx, key)
	m.forgetParty(ctx, key)
	_ = m.store.ZRem(ctx, boardKey(), key)
	_ = m.store.ZRem(ctx, retiredKey(), key)
	m.smu.Unlock()
	m.dropHero(key)
}

// Retire takes the hero under key out of play when account linking merges it
// away: off the boards, out of its guild and offline. Its sheet and items stay
// in the store, unreachable, so nothing is destroyed. After an error the hero may
// still be in play: call it again.
func (m *Manager) Retire(key string) error {
	ctx := context.Background()
	if left := m.dropFromGuild(ctx, key); left > 0 && m.rules.Name() == "stream" {
		// theirs again if they come back
		if _, err := m.store.HIncr(ctx, sheetKey(key), "gold", left); err != nil {
			m.log.Error("a retired hero didn't get what was left in their guild's vault", "hero", key, "gold", left, "err", err)
		}
	}
	m.forgetParty(ctx, key)
	err := errors.Join(m.store.ZRem(ctx, boardKey(), key), m.markRetired(ctx, key))
	m.dropHero(key)
	return err
}

// markRetired stops key's hero answering to its name.
func (m *Manager) markRetired(ctx context.Context, key string) error {
	sheet, err := m.store.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return err
	}
	if _, enrolled := sheet["level"]; !enrolled || sheet["retired"] != 0 {
		return nil // never write to a sheet that isn't there: that would enrol them
	}
	if _, err := m.store.ZIncr(ctx, retiredKey(), key, 1); err != nil { // off the board, so wipeAll finds it here
		return err
	}
	if err := m.store.HSet(ctx, sheetKey(key), "retired", 1); !errors.Is(err, errNoHero) {
		return err
	}
	return nil // wiped just now
}

// dropHero takes key offline on every nick and tells the live API it's gone
// from the boards.
func (m *Manager) dropHero(key string) {
	m.mu.Lock()
	was := m.onlineKeyLocked(key)
	for ok, p := range m.online {
		if p.key == key {
			delete(m.online, ok)
		}
	}
	m.mu.Unlock()
	if was {
		m.publish(Event{Kind: EventOffline, Hero: key})
	}
	m.publish(Event{Kind: EventLevel, Hero: key})
}

// HeroLevel is the level of the hero under key, and whether there is one.
func (m *Manager) HeroLevel(key string) (int64, bool) {
	lvl, ok, _ := ReadHeroLevel(context.Background(), m.store, key)
	return lvl, ok
}

// ReadHeroLevel is HeroLevel for a world that isn't running, from its store.
func ReadHeroLevel(ctx context.Context, st store.Store, key string) (level int64, ok bool, err error) {
	sheet, err := st.HGetAll(ctx, sheetKey(key))
	if err != nil {
		return 0, false, err
	}
	level, ok = sheet["level"]
	return level, ok, nil
}

// tellWiped says the realm was reset where it was asked for, and in every other
// chat that had a hero online: they all just lost theirs.
func (m *Manager) tellWiped(msg chat.Message, everyone []player, n int) {
	const line = "💥 the realm is wiped clean — %d characters gone. a new age begins."
	m.answer(msg.Network, msg.Channel, line, n)
	if m.announce == AnnounceNone {
		return
	}
	type place struct{ network, channel string }
	told := map[place]bool{{msg.Network, msg.Channel}: true}
	for _, p := range everyone {
		if at := (place{p.network, p.channel}); p.network != "" && !told[at] {
			told[at] = true
			m.out.Say(at.network, at.channel, fmt.Sprintf(line, n))
		}
	}
}

// wipeAll erases every character and clears the active quest. Returns the count.
func (m *Manager) wipeAll(ctx context.Context) int {
	m.smu.Lock()
	top, _ := m.store.ZTop(ctx, boardKey(), 100000)
	retired, _ := m.store.ZTop(ctx, retiredKey(), 100000)
	for _, e := range slices.Concat(top, retired) {
		m.eraseHero(ctx, e.Member)
	}
	_ = m.store.Del(ctx, retiredKey())
	_ = m.store.Del(ctx, boardKey())
	m.bookMu.Lock()
	m.gmu.Lock()
	m.guilds = nil
	m.gmu.Unlock()
	_ = m.store.Del(ctx, guildsKey())
	m.bookMu.Unlock()
	m.smu.Unlock()
	m.qmu.Lock()
	m.quest = nil
	m.qmu.Unlock()
	m.saveQuest(ctx)
	m.pmu.Lock()
	m.parties = nil
	m.pmu.Unlock()
	m.saveParties(ctx)
	m.clearBoss(ctx)
	m.mu.Lock()
	was := m.online
	m.online = map[string]player{}
	m.mu.Unlock()
	m.pausedAt.Store(0)
	m.paused.Store(false)
	m.savePause(ctx)
	gone := map[string]bool{}
	for _, p := range was { // a hero can be here in more than one chat
		if !gone[p.key] {
			gone[p.key] = true
			m.publish(Event{Kind: EventOffline, Hero: p.key})
		}
	}
	if len(top) > 0 {
		m.publish(Event{Kind: EventLevel, Hero: top[0].Member}) // the boards are empty now
	}
	return len(top)
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// SetPlays says who already plays somewhere else: they get a hero here as soon as
// they're seen, without having to ask again. fn is only called for somebody with
// no hero here. Call it before the world starts.
func (m *Manager) SetPlays(fn func(key string) bool) { m.plays = fn }

// Present marks an enrolled player online when a presence source sees them
// (a channel join, a NAMES sweep after a restart, a chat message). Strangers
// who never ran !rpg anywhere stay offline. NAMES carries no account tag, but linked
// players are linked by nick, so the resolver still finds their character.
func (m *Manager) Present(network, nick, account, channel string) {
	if account == "" && m.moveTo(network, nick, channel) {
		return
	}
	pkey := m.resolve(network, account, nick)
	sheet, err := m.store.HGetAll(context.Background(), sheetKey(pkey))
	if err != nil {
		return
	}
	if _, enrolled := sheet["level"]; !enrolled {
		if pkey == "" || m.plays == nil || !m.plays(pkey) {
			return
		}
		// They may have typed !rpg while we asked, and enrolling twice starts them
		// again. Not knowing isn't the same as no hero, either.
		if _, ok, err := ReadHeroLevel(context.Background(), m.store, pkey); err != nil {
			return
		} else if !ok {
			m.enroll(context.Background(), pkey)
		}
	}
	m.setOnline(network, nick, account, channel, pkey)
}

// moveTo notes which channel someone who's already online is in now. They keep
// the hero they came online with: after a rename the new nick's own name isn't
// what it's kept under. In a world that's all one stream, only a rename counts.
func (m *Manager) moveTo(network, nick, channel string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.shared.Key(network, nick, "")
	p, ok := m.online[entry]
	if !ok || m.streams == nil && strings.EqualFold(p.seenAs, nick) {
		return false
	}
	p.channel = channel
	m.online[entry] = p
	return true
}

// penalizeOnline adds secs to an online player's clock.
func (m *Manager) penalizeOnline(network, nick, account string, secs int64) {
	if secs == 0 {
		return
	}
	if p, ok := m.onlinePlayer(network, nick, account); ok {
		_, _ = m.store.HIncr(context.Background(), sheetKey(p.key), "ttl", secs)
	}
}

// SetRuleset picks this world's rules. The default is Classic. Call it before
// the world starts ticking or handling messages.
func (m *Manager) SetRuleset(r Ruleset) {
	if r == nil {
		r = Classic{}
	}
	m.rules = r
}

// SetSharedNicks says on which networks two people can go by the same nick, so
// their heroes don't take each other's place online. Call it before the world
// starts.
func (m *Manager) SetSharedNicks(s presence.SharedNicks) { m.shared = s }

// Ruleset returns this world's rules.
func (m *Manager) Ruleset() Ruleset { return m.rules }

// hero builds the Ruleset's view of a player from their sheet.
func (m *Manager) hero(ctx context.Context, p player) Hero {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	return Hero{Key: p.key, Nick: p.nick, Level: sheet["level"], LevelTime: m.ttlFor(sheet["level"])}
}

// heroFor is hero for whoever this is, online or not.
func (m *Manager) heroFor(network, nick, account string) Hero {
	p, ok := m.onlinePlayer(network, nick, account)
	if !ok {
		p = player{network: network, nick: nick, key: m.resolve(network, account, nick)}
	}
	return m.hero(context.Background(), p)
}

// absentQuestReason is how a ruined quest describes each way of leaving.
var absentQuestReason = map[presence.AbsentReason]string{
	presence.Part:    "abandoned the party",
	presence.Quit:    "vanished from the realm",
	presence.Kick:    "was hurled from the channel",
	presence.Timeout: "wandered off",
}

// Absent takes a player offline. The ruleset decides what leaving costs: in
// classic, part, quit and kick add a penalty and break any quest the player was
// on, and a timeout just stops progress. In a world several streamers share, a
// part or a kick is free while the hero is still here on another network.
func (m *Manager) Absent(network, nick, account string, reason presence.AbsentReason) {
	if m.streams != nil && (reason == presence.Part || reason == presence.Kick) && m.inAnotherChat(network, nick, account) {
		reason = presence.Timeout
	}
	delta, fails := m.rules.OnAbsent(m.heroFor(network, nick, account), reason)
	m.penalizeOnline(network, nick, account, delta) // only bites if they were online
	if fails {
		m.failQuestBy(network, nick, account, absentQuestReason[reason])
	}
	m.mu.Lock()
	entry := m.shared.Key(network, nick, account)
	p, was := m.online[entry]
	delete(m.online, entry)
	gone := was && !m.onlineKeyLocked(p.key)
	m.mu.Unlock()
	if gone {
		m.publish(Event{Kind: EventOffline, Hero: p.key})
	}
}

// inAnotherChat reports whether this person's hero is also online through
// another chat identity.
func (m *Manager) inAnotherChat(network, nick, account string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.shared.Key(network, nick, account)
	p, ok := m.online[entry]
	if !ok {
		return false
	}
	for e, o := range m.online {
		if e != entry && o.key == p.key && !o.web {
			return true
		}
	}
	return false
}

// LeaveChannel is the world no longer playing in a channel. Whoever was online
// there goes offline, whatever the ruleset charges for leaving: they didn't. A
// hero with the game open stays, with nowhere to be announced. So does anyone in
// elsewhere, which is the channel they're still in, by presence.SharedNicks.Key.
func (m *Manager) LeaveChannel(network, channel string, elsewhere map[string]string) {
	var gone []string
	m.mu.Lock()
	for entry, p := range m.online {
		switch {
		case p.network != network || !strings.EqualFold(p.channel, channel):
		case p.web:
			p.network, p.channel = "", ""
			m.online[entry] = p
		case elsewhere[entry] != "":
			p.channel = elsewhere[entry]
			m.online[entry] = p
		default:
			delete(m.online, entry)
			if !m.onlineKeyLocked(p.key) {
				gone = append(gone, p.key)
			}
		}
	}
	m.mu.Unlock()
	for _, key := range gone {
		m.publish(Event{Kind: EventOffline, Hero: key})
	}
}

// failQuestBy ruins the active quest if (network, nick) is a quester.
func (m *Manager) failQuestBy(network, nick, account, reason string) {
	m.questViolation(context.Background(), m.heroFor(network, nick, account).Key, reason)
}

// OnNick follows the player to their new nick. The ruleset prices the rename:
// in classic it's a penalty and a ruined quest.
func (m *Manager) OnNick(ev event.Event) {
	if ev.Kind != event.Nick {
		return
	}
	delta, fails := m.rules.OnRename(m.heroFor(ev.Network, ev.Nick, ev.Account))
	m.penalizeOnline(ev.Network, ev.Nick, ev.Account, delta) // only bites if they were online
	if fails {
		m.failQuestBy(ev.Network, ev.Nick, ev.Account, "slipped away under a new name")
	}
	m.mu.Lock()
	from := m.shared.Key(ev.Network, ev.Nick, ev.Account)
	if p, ok := m.online[from]; ok {
		delete(m.online, from)
		p.nick = ev.Text
		m.online[m.shared.Key(ev.Network, ev.Text, ev.Account)] = p
	}
	m.mu.Unlock()
}

// Tick advances every online player toward their next level by one interval.
func (m *Manager) Tick() {
	if m.paused.Load() {
		return // the game is paused by an admin
	}
	step := int64(m.interval / time.Second)
	if step < 1 {
		step = 1
	}
	m.sheets.recheck()
	m.tellArrivals(context.Background())
	m.weatherTick(context.Background())    // roll a fresh sky when the old one blows out
	m.worldEventTick(context.Background()) // begin/end a realm-wide modifier
	m.maybeEvent(context.Background())
	m.maybeMonster(context.Background())
	m.questTick(context.Background())
	m.partyTick(context.Background())
	m.guildRaidTick(context.Background())  // advance any guild raids
	m.worldBossTick(context.Background())  // advance an active raid
	m.maybeWorldBoss(context.Background()) // or rarely raise one
	m.wanderTick(context.Background())
	roster := m.snapshot()
	fellows := fellowshipPct(len(roster)) // idling together speeds everyone up
	m.eachHero(roster, func(p player) {
		ctx := context.Background()
		if m.tickBody(ctx, p) {
			return // downed and recovering — no progress this tick
		}
		pstep := m.speedUp(step, fellows, m.guildPct(p.key, roster)+m.guildSwiftness(p.key)) // guildmates + vault perks
		lvl, ok := m.advance(ctx, p.key, pstep)
		if !ok {
			return
		}
		m.drama(p.network, p.channel, "✨ %s has attained level %d! the idle is strong with this one.", p, lvl)
		m.publish(Event{Kind: EventLevel, Hero: p.key, Level: lvl})
		m.findItem(ctx, p, lvl)
		m.battle(ctx, p, lvl)
	})
	for _, p := range roster { // every online sheet moved this tick
		m.publish(Event{Kind: EventHero, Hero: p.key})
	}
	m.publish(Event{Kind: EventMoves})
}

// A hero's tick is several store calls, one after another: about 8, or 4 ms a hero
// over Redis (#443). One hero after another, a world of 2,400 took 10 s a tick. So
// a big roster is ticked tickWorkers heroes at a time. Nothing new can race: chat
// commands already change sheets while a tick runs, which is what the Manager's
// locks are for. A small roster stays in order, so a seeded game plays the same.
const (
	tickWorkers      = 16
	tickParallelFrom = 32 // heroes online before a tick works on several at once
)

// eachHero runs one hero's tick for everyone on the roster, and returns when all
// of them are done.
func (m *Manager) eachHero(roster []player, tick func(player)) {
	workers := m.tickWorkers
	if workers == 0 {
		workers = tickWorkers
	}
	if workers < 2 || len(roster) < tickParallelFrom {
		for _, p := range roster {
			tick(p)
		}
		return
	}
	heroes := make(chan player)
	var wg sync.WaitGroup
	for range min(workers, len(roster)) {
		wg.Go(func() {
			for p := range heroes {
				tick(p)
			}
		})
	}
	for _, p := range roster {
		heroes <- p
	}
	close(heroes)
	wg.Wait()
}

// tickBody is a tick for everything about a hero but their level: where they are, what
// ails them, their health. It reports whether they're down. They're read once, and
// again only after something that could have changed what the rest looks at: with a
// store across a network, reading is most of what a tick costs.
func (m *Manager) tickBody(ctx context.Context, p player) (down bool) {
	read := func() (map[string]int64, bool) {
		sheet, err := m.store.HGetAll(ctx, sheetKey(p.key))
		return sheet, err == nil
	}
	sheet, ok := read()
	if !ok {
		return false
	}
	if sheet["dgn"] > 0 {
		m.dungeonTick(ctx, p) // delving: push into the next room instead of roaming
		if sheet, ok = read(); !ok {
			return false
		}
	} else {
		m.moveOnMap(ctx, p, sheet) // wander the world map (or travel to a town)
		m.maybeDiscoverDungeon(ctx, p)
	}
	poisoned := sheet["poison"] > 0
	m.tickStatus(ctx, p, sheet) // poison and other timed effects sap/decay
	if poisoned {
		if sheet, ok = read(); !ok {
			return false
		}
	}
	if sheet["dmg"] <= 0 {
		return false // unhurt
	}
	class, _ := m.store.GetStr(ctx, classKey(p.key))
	if isDowned(sheet, class) && m.drinkIfDowned(ctx, p) {
		if sheet, ok = read(); !ok {
			return false
		}
	}
	return m.tickHP(ctx, p.key, class, sheet)
}

// speedUp is a tick's seconds with both bonuses, each a percentage with 100 for none.
func (m *Manager) speedUp(step, fellows, guild int64) int64 {
	if m.rules.Name() != "stream" {
		return step * fellows / 100 * guild / 100
	}
	return m.fairly(step*fellows*guild, 100*100)
}

// fairly is n/d, rounded up as often as the remainder says: 10.5 is 10 half the time
// and 11 the rest. Rounding down would lose a small bonus on a small number for good.
func (m *Manager) fairly(n, d int64) int64 {
	whole, rest := n/d, n%d
	if rest > 0 && int64(m.roll(int(d))) < rest {
		whole++
	}
	return whole
}

// advance takes secs off a hero's time to level. When that runs out they gain a
// level, and it returns the new one.
func (m *Manager) advance(ctx context.Context, key string, secs int64) (level int64, ok bool) {
	m.smu.Lock()
	defer m.smu.Unlock()
	ttl, err := m.store.HIncr(ctx, sheetKey(key), "ttl", -secs)
	if err != nil || ttl > 0 {
		return 0, false
	}
	level, err = m.store.HIncr(ctx, sheetKey(key), "level", 1)
	if err != nil {
		return 0, false
	}
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	_ = m.store.HSet(ctx, sheetKey(key), "ttl", m.ttlForReb(level, sheet["reb"]))
	m.rank(ctx, key, level)
	return level, true
}

const battleSec = 8 // seconds-per-level swing in a fight

// battle pits the just-levelled player against a random other online player,
// weighted by item power (idlerpg.net's level-up combat). Winner's clock speeds
// up, loser's slows; small chance of a critical strike for a bigger swing.
func (m *Manager) battle(ctx context.Context, p player, level int64) {
	opp, ok := m.randomOpponent(p.key)
	if !ok {
		return // no one else to fight
	}
	mine, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	theirs, _ := m.store.HGetAll(ctx, sheetKey(opp.key))
	myPow, oppPow := itemSum(mine), itemSum(theirs)

	// Alignment: good is blessed in combat (+11%); evil is chaotic (crits 2× as often).
	effPow := myPow
	if mine["align"] == 1 {
		effPow = myPow * 111 / 100
	}
	// Class: your primary ability's modifier sharpens (or dulls) your attack.
	myClass, _ := m.store.GetStr(ctx, classKey(p.key))
	effPow += classAttackMod(mine, myClass)
	if effPow < 0 {
		effPow = 0
	}
	critOdds := 10
	if mine["align"] == 2 {
		critOdds = 5
	}
	win := m.roll(int(effPow)+1) >= m.roll(int(oppPow)+1)
	amt := int64(m.roll(int(level)+1)+1) * battleSec
	crit := m.roll(critOdds) == 0
	if crit {
		amt *= 5
	}

	verb, dir, sign := "won", "sooner", int64(-1)
	downed := false
	if !win {
		verb, dir, sign = "lost", "later", int64(1)
		// Losing the bout also costs blood — and can leave you downed.
		hurt := int64(m.roll(int(level)+3) + 2)
		if crit {
			hurt *= 2
		}
		m.damage(ctx, p.key, hurt)
		after, _ := m.store.HGetAll(ctx, sheetKey(p.key))
		downed = isDowned(after, myClass)
	}
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", sign*amt)

	critStr := ""
	if crit {
		critStr = " a CRITICAL"
	}
	m.aside(p.network, p.channel, "🗡️ %s [%d] challenged %s [%d] in combat and %s%s — %s %s.",
		p, myPow, opp, oppPow, verb, critStr, dur(amt), dir)
	if downed {
		m.aside(p.network, p.channel, "💢 %s is beaten down to 0 HP and must recover before pressing on.", p)
	}
}

const eventOdds = 6 // ~1-in-N chance an event fires each tick, for the world or for each hero (see OwnLuck)

// maybeEvent occasionally visits luck (good or bad) on online players —
// idlerpg.net's godsends, calamities, and the Hand of God.
func (m *Manager) maybeEvent(ctx context.Context) {
	odds := eventOdds
	if m.eventKind() == "tempest" { // a Storm of Fate: the gods meddle far more
		odds = 3
	}
	for _, p := range m.struck(odds) {
		m.fateful(ctx, p)
	}
}

// fateful is one stroke of luck, good or bad, for p.
func (m *Manager) fateful(ctx context.Context, p player) {
	switch m.roll(4) {
	case 0:
		m.godsend(ctx, p)
	case 1:
		m.calamity(ctx, p)
	case 2:
		m.handOfGod(ctx, p)
	default:
		m.merchant(ctx, p)
	}
}

// pctOfTTL returns lo..hi percent of the player's current time-to-level, or of
// the ruleset's RewardSpan if that's less.
func (m *Manager) pctOfTTL(ctx context.Context, key string, lo, hi int) int64 {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	ttl := sheet["ttl"]
	if ttl <= 0 {
		return 0
	}
	if span := m.rules.RewardSpan(); span > 0 {
		ttl = min(ttl, span)
	}
	pct := int64(lo + m.roll(hi-lo+1))
	amt := ttl * pct / 100
	if amt < 1 {
		amt = 1
	}
	return amt
}

func (m *Manager) godsend(ctx context.Context, p player) {
	amt := m.pctOfTTL(ctx, p.key, 5, 12)
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", -amt)
	m.drama(p.network, p.channel, "🍀 godsend! the gods smile on %s — %s closer to the next level.", p, dur(amt))
}

func (m *Manager) calamity(ctx context.Context, p player) {
	// half the time it's lost time, half the time an item loses its luster.
	if m.roll(2) == 0 {
		if slot, nl, ok := m.dullItem(ctx, p.key); ok {
			m.drama(p.network, p.channel, "💀 calamity! %s's %s loses its luster — now level %d.", p, slot, nl)
			return
		}
	}
	amt := m.pctOfTTL(ctx, p.key, 5, 12)
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", amt)
	m.drama(p.network, p.channel, "💀 calamity! disaster befalls %s — %s further from the next level.", p, dur(amt))
}

// dullItem takes a tenth off the level of one of key's items, and returns which
// and what's left. It's false when they have none. On stream a level 1 item is
// left alone: a tenth off is all of it.
func (m *Manager) dullItem(ctx context.Context, key string) (slot string, level int64, ok bool) {
	m.smu.Lock()
	defer m.smu.Unlock()
	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	least := int64(1)
	if m.rules.Name() == "stream" {
		least = 2
	}
	var owned []string
	for _, s := range itemSlots {
		if sheet[itemField(s)] >= least {
			owned = append(owned, s)
		}
	}
	if len(owned) == 0 {
		return "", 0, false
	}
	slot = owned[m.roll(len(owned))]
	level = sheet[itemField(slot)] * 9 / 10
	_ = m.store.HSet(ctx, sheetKey(key), itemField(slot), level)
	return slot, level, true
}

func (m *Manager) handOfGod(ctx context.Context, p player) { m.handOfGodAs(ctx, p, m.drama) }

func (m *Manager) handOfGodAs(ctx context.Context, p player, say voice) {
	amt := m.pctOfTTL(ctx, p.key, 15, 30)
	if m.roll(2) == 0 {
		_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", -amt)
		say(p.network, p.channel, "✋ the Hand of God carries %s %s forward!", p, dur(amt))
		return
	}
	_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", amt)
	say(p.network, p.channel, "✋ the Hand of God flings %s %s backward!", p, dur(amt))
}

// randomOnline picks any online player.
func (m *Manager) randomOnline() (player, bool) {
	m.mu.Lock()
	all := m.rosterLocked()
	m.mu.Unlock()
	if len(all) == 0 {
		return player{}, false
	}
	return all[m.roll(len(all))], true
}

// struck picks who chance finds this tick, at 1-in-odds: each online hero on
// their own roll, or one hero on the world's.
func (m *Manager) struck(odds int) []player {
	if !m.rules.OwnLuck() {
		if m.roll(odds) != 0 {
			return nil
		}
		if p, ok := m.randomOnline(); ok {
			return []player{p}
		}
		return nil
	}
	var out []player
	for _, p := range m.snapshot() {
		if m.roll(odds) == 0 {
			out = append(out, p)
		}
	}
	return out
}

// randomOpponent picks a random online player whose character differs from key.
func (m *Manager) randomOpponent(key string) (player, bool) {
	m.mu.Lock()
	var others []player
	for _, p := range m.rosterLocked() {
		if p.key != key {
			others = append(others, p)
		}
	}
	m.mu.Unlock()
	if len(others) == 0 {
		return player{}, false
	}
	return others[m.roll(len(others))], true
}

// findItem rolls an item drop on level-up; equips + announces it only if it beats
// what's in that slot (idlerpg.net behavior). It reports whether it equipped one.
func (m *Manager) findItem(ctx context.Context, p player, level int64) bool {
	return m.findItemAs(ctx, p, level, nil)
}

// findItemAs is findItem told in say. With nil, epics and legendaries are drama
// and the rest is an aside.
func (m *Manager) findItemAs(ctx context.Context, p player, level int64, say voice) bool {
	slot := itemSlots[m.roll(len(itemSlots))]
	found := int64(m.roll(int(level)+1) + 1) // 1..level+1
	rIdx := int64(m.pickRarity(level))
	afx, name, scrap, ok := m.equipFind(ctx, p.key, slot, found, rIdx)
	if !ok {
		return false // the find isn't an upgrade
	}

	label := rarityName(rIdx)
	out := fmt.Sprintf(" found %s %s level %d %s", article(label), label, found, slot)
	if name != "" {
		out += " — “" + name + "”"
	}
	out += affixSuffix(afx)
	if scrap > 0 {
		out += fmt.Sprintf(" (salvaged the old one for %dg)", scrap)
	}
	if say == nil {
		say = m.aside
		if rarities[rIdx].named { // epic & legendary finds are feed-worthy; commons aren't
			say = m.drama
		}
	}
	say(p.network, p.channel, "%s%s!", p, out)
	if rarities[rIdx].name == "legendary" {
		m.awardFeat(ctx, p, 1<<4) // Treasure Hunter
		m.bumpStat("legendaries", 1)
	}
	return true
}

// equipFind puts a find in slot if it beats what's there, and returns its
// affixes and name, and the gold the old one was scrapped for.
func (m *Manager) equipFind(ctx context.Context, key, slot string, found, rIdx int64) (afx int64, name string, scrap int64, ok bool) {
	m.smu.Lock()
	defer m.smu.Unlock()
	newPow := found * rarityMult(rIdx) / 100

	sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
	curPow := sheet[itemField(slot)] * rarityMult(sheet[rarityField(slot)]) / 100
	if newPow <= curPow {
		return 0, "", 0, false
	}
	// Salvage the old gear instead of discarding it — scrap gold for any item the
	// new find replaces, so every drop is worth something.
	if curPow > 0 {
		scrap = curPow/3 + 1
		_, _ = m.store.HIncr(ctx, sheetKey(key), "gold", scrap)
		m.bumpStat("gold", scrap)
	}
	_ = m.store.HSet(ctx, sheetKey(key), itemField(slot), found)
	_ = m.store.HSet(ctx, sheetKey(key), rarityField(slot), rIdx)
	afx = m.rollAffixes(rIdx) // magical properties, scaled by rarity
	_ = m.store.HSet(ctx, sheetKey(key), affixField(slot), afx)

	if rarities[rIdx].named {
		name = m.magicName(slot, rarities[rIdx].name == "legendary")
		_ = m.store.SetStr(ctx, nameKey(key, slot), name)
	} else {
		_ = m.store.Del(ctx, nameKey(key, slot)) // clear any prior name on replace
	}
	m.recordFind(ctx, key, rarityName(rIdx))
	return afx, name, scrap, true
}

// itemSum is the character's total equipment power.
func itemSum(sheet map[string]int64) int64 {
	var sum int64
	for _, s := range itemSlots {
		if lvl := sheet[itemField(s)]; lvl > 0 {
			sum += lvl * rarityMult(sheet[rarityField(s)]) / 100
		}
	}
	return sum
}

// items renders a player's equipment + power.
func (m *Manager) items(msg chat.Message) string {
	ctx := context.Background()
	pkey := m.resolve(msg.Network, msg.Account, msg.Nick)
	sheet, _ := m.store.HGetAll(ctx, sheetKey(pkey))
	if _, ok := sheet["level"]; !ok {
		return "you're not playing. !rpg to start the grind."
	}
	var parts []string
	for _, s := range itemSlots {
		lvl := sheet[itemField(s)]
		if lvl <= 0 {
			continue
		}
		part := fmt.Sprintf("%s %s %d", rarityName(sheet[rarityField(s)]), s, lvl)
		if name, _ := m.store.GetStr(ctx, nameKey(pkey, s)); name != "" {
			part += " “" + name + "”"
		}
		part += affixSuffix(sheet[affixField(s)])
		parts = append(parts, part)
	}
	gear := "nothing yet"
	if len(parts) > 0 {
		gear = strings.Join(parts, ", ")
	}
	return fmt.Sprintf("%s — power %d · %s", msg.Nick, itemSum(sheet), gear)
}

func (m *Manager) ttlFor(level int64) int64 {
	secs := m.baseTTL.Seconds() * math.Pow(growth, float64(level))
	if math.IsInf(secs, 1) || secs > ttlCap {
		return ttlCap
	}
	return int64(secs)
}

func (m *Manager) setOnline(network, nick, account, channel, key string) {
	// Not on a rename: an IRC hero keyed by nick stays under the old one.
	m.sawNick(network, nick, key)
	m.nameHero(network, nick, account, key)
	if m.needsTab != nil && m.needsTab(network, channel) {
		return
	}
	m.mu.Lock()
	fresh := !m.onlineKeyLocked(key)
	m.online[m.shared.Key(network, nick, account)] = player{network: network, nick: nick, channel: channel, key: key, seenAs: nick, account: account}
	m.mu.Unlock()
	if fresh {
		m.publish(Event{Kind: EventOnline, Hero: key})
		m.arrive(key)
	}
}

func (m *Manager) onlinePlayer(network, nick, account string) (player, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.online[m.shared.Key(network, nick, account)]
	return p, ok
}

func (m *Manager) snapshot() []player {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rosterLocked()
}

// dur says a number of seconds in words, in its two largest units: "30 minutes",
// "1 hour 5 minutes", "2 days 3 hours".
func dur(secs int64) string {
	secs = max(secs, 0)
	units := []struct {
		secs int64
		name string
	}{{86400, "day"}, {3600, "hour"}, {60, "minute"}, {1, "second"}}
	for i, u := range units {
		n := secs / u.secs
		if n == 0 {
			continue
		}
		out := count(n, u.name, u.name+"s")
		if i+1 < len(units) {
			if next := units[i+1]; secs%u.secs >= next.secs {
				out += " " + count(secs%u.secs/next.secs, next.name, next.name+"s")
			}
		}
		return out
	}
	return "0 seconds"
}

// count is a number with the right word after it: "1 room", "3 rooms".
func count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
