package game

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/castwright/questwright/presence"
)

// Hero is what a Ruleset sees of a player when it prices an action.
type Hero struct {
	Key       string // resolved character key
	Nick      string
	Level     int64
	LevelTime int64 // seconds the hero's current level takes in total
}

// StreamKind is a kind of stream event a platform adapter reports.
type StreamKind int

const (
	Sub       StreamKind = iota // a new subscription
	Resub                       // a renewed subscription
	Gift                        // gifted subscriptions (Count of them); Actor may be empty when anonymous
	Raid                        // another channel raided in with Count viewers
	Cheer                       // Twitch bits (Amount)
	SuperChat                   // a YouTube Super Chat (Amount)
	Member                      // a YouTube channel membership
	Follow                      // a follow
	Tip                         // money through a tipping service (Amount); no Actor, since donors type their own name
)

// StreamEvent is something a stream's audience did that a world can react to.
// One Manager is one world, so the event carries no world ID: the server routes
// each event to its world.
type StreamEvent struct {
	Kind    StreamKind
	Network string // where to announce, and which network Actor is on
	Channel string
	Actor   string // the viewer's nick; empty for anonymous gifts
	Account string // the viewer's verified account, when known
	Amount  int64  // Cheer/SuperChat/Tip value in cents (bits count 1:1)
	Count   int64  // Gift: subs gifted. Raid: viewers raiding in.
}

// EffectKind is what a world does in response to a stream event.
type EffectKind int

const (
	NoEffect  EffectKind = iota
	WorldBoss            // raise a world boss; Scale extra raiders join the HP pool
	LootDrop             // drop loot; Scale drops
	Godsend              // pull a hero toward their next level; Scale weights it
)

// Effect is a Ruleset's answer to a stream event.
type Effect struct {
	Kind  EffectKind
	Scale int64
}

// Ruleset holds the decisions that differ between worlds: what chatting,
// leaving and renaming cost, and what a stream event does. ttlDelta is seconds
// added to the hero's time to level (negative pulls them closer).
type Ruleset interface {
	Name() string
	OnChat(h Hero, msgLen int64) (ttlDelta int64, failsQuest bool)
	OnAbsent(h Hero, reason presence.AbsentReason) (ttlDelta int64, failsQuest bool)
	OnRename(h Hero) (ttlDelta int64, failsQuest bool)
	OnStreamEvent(ev StreamEvent) Effect

	Welcome(nick string) string // what a new hero is told
	StatusNote() string         // the aside after !rpg's status line
	// QuestRisk ends a quest's announcement and its !rpg quest line, saying what
	// would ruin it. kind is "time", "map" or "hunt".
	QuestRisk(kind string) (launch, status string)
	// Fellows is how many heroes !rpg who works the fellowship bonus out from:
	// here is those on the asker's network, world is everyone online.
	Fellows(here, world int) int
	// Roams says a wandering hero keeps to one direction for a while, rather than
	// taking every step at random.
	Roams() bool
	// RewardSpan is the most time left, in seconds, that a reward or setback takes
	// its share of. 0 means all of it, however long the level.
	RewardSpan() int64
	// OwnLuck says every online hero rolls for their own random fights and events,
	// rather than one roll for the whole world landing on one of them.
	OwnLuck() bool
}

// RulesetByName returns the ruleset a world config names. Empty means classic.
func RulesetByName(name string) (Ruleset, error) {
	switch strings.ToLower(name) {
	case "", "classic":
		return Classic{}, nil
	case "stream":
		return &Stream{}, nil
	default:
		return nil, fmt.Errorf("unknown ruleset %q (want classic or stream)", name)
	}
}

// Classic is IdleRPG as it's played on IRC, frozen: talking, leaving and
// renaming all cost time and break a quest, and stream events do nothing.
type Classic struct{}

// Penalties (seconds added to time-to-level) for abandoning the idle, idlerpg.net-style.
const (
	partPenalty = 200
	quitPenalty = 20
	nickPenalty = 30
	kickPenalty = 250
)

func (Classic) Name() string { return "classic" }

func (Classic) OnChat(h Hero, msgLen int64) (int64, bool) {
	return talkPenalty(h.Level, h.LevelTime, msgLen), true
}

func (Classic) OnAbsent(_ Hero, reason presence.AbsentReason) (int64, bool) {
	switch reason {
	case presence.Part:
		return partPenalty, true
	case presence.Quit:
		return quitPenalty, true
	case presence.Kick:
		return kickPenalty, true
	default:
		return 0, false
	}
}

func (Classic) OnRename(Hero) (int64, bool) { return nickPenalty, true }

func (Classic) OnStreamEvent(StreamEvent) Effect { return Effect{} }

func (Classic) Welcome(nick string) string {
	return "welcome to the grind, " + nick + ". you're level 0 — roll for stats and hush. (!rpg sheet)"
}

func (Classic) StatusNote() string { return "stop talking, it hurts." }

func (Classic) QuestRisk(kind string) (launch, status string) {
	switch kind {
	case "map":
		return " one stray word or wandering step and the party is lost.", " one stray word or step and it's ruined."
	case "hunt":
		return " — but a stray word or departure still ends it.", " one peep or departure and it's ruined."
	default:
		return " — but only if every one of them stays put and SILENT.", " — one peep or departure and it's ruined."
	}
}

// Fellows is the asker's network, which is what classic has always shown. The
// bonus heroes get counts the whole world, so in a world on several networks it
// can be higher.
func (Classic) Fellows(here, _ int) int { return here }

func (Classic) Roams() bool { return false }

func (Classic) RewardSpan() int64 { return 0 }

func (Classic) OwnLuck() bool { return false }

// talkPenalty is the time (seconds) added to a talker's clock for a message of
// msgLen chars at the given level. It scales with the level's own duration
// (levelTime), so it bites proportionally at every level — a few seconds for a
// newbie, hours for a legend — floored and capped to a small slice of the level
// so a single slip stings without instantly delevelling you.
func talkPenalty(level, levelTime, msgLen int64) int64 {
	if msgLen > talkCharCap {
		msgLen = talkCharCap
	}
	if msgLen < 1 {
		msgLen = 1
	}
	pen := msgLen * (1 + level/4)
	if floor := levelTime / 300; pen < floor { // at least ~0.33% of the level
		pen = floor
	}
	if ceil := levelTime / 20; ceil > 0 && pen > ceil { // never more than ~5% of the level
		pen = ceil
	}
	if pen < 1 {
		pen = 1
	}
	return pen
}

// talkPenalty is classic's talk penalty at this world's pace.
func (m *Manager) talkPenalty(level, msgLen int64) int64 {
	return talkPenalty(level, m.ttlFor(level), msgLen)
}

// Stream is for a streamer's chat: chatting, leaving and renaming are free, and
// the audience's subs, raids and cheers shake up the world.
//
// The chat bonus is off by default. Set ChatBonus to take that many seconds off
// a hero's clock per message, up to ChatBonusCap seconds per hero per hour.
type Stream struct {
	ChatBonus    int64
	ChatBonusCap int64
	Now          func() time.Time // defaults to time.Now

	mu   sync.Mutex
	used map[string]bonusWindow
}

type bonusWindow struct {
	start time.Time
	used  int64
}

func (*Stream) Name() string { return "stream" }

func (s *Stream) OnChat(h Hero, _ int64) (int64, bool) {
	if s.ChatBonus <= 0 || s.ChatBonusCap <= 0 {
		return 0, false
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used == nil {
		s.used = map[string]bonusWindow{}
	}
	w := s.used[h.Key]
	if now.Sub(w.start) >= time.Hour {
		w = bonusWindow{start: now}
	}
	bonus := min(s.ChatBonus, s.ChatBonusCap-w.used)
	if bonus <= 0 {
		return 0, false
	}
	w.used += bonus
	s.used[h.Key] = w
	return -bonus, false
}

func (*Stream) OnAbsent(Hero, presence.AbsentReason) (int64, bool) { return 0, false }

func (*Stream) OnRename(Hero) (int64, bool) { return 0, false }

func (*Stream) Welcome(nick string) string {
	names := classNames()
	return fmt.Sprintf("welcome to the grind, %s! your hero fights and levels by itself while you're here. pick a class: !rpg class %s (or %s).",
		nick, names[0], strings.Join(names[1:], ", "))
}

func (*Stream) StatusNote() string { return "keep chatting, it's free." }

func (*Stream) QuestRisk(kind string) (launch, status string) {
	switch kind {
	case "map":
		return " chat all you like, it won't slow them down.", " chatting won't hurt it."
	case "hunt":
		return " — and chatting is free.", " chatting won't hurt it."
	default:
		return " — chat all you like, it won't hold them up.", " — chatting won't hurt it."
	}
}

// Fellows is the whole world: the bonus heroes really get.
func (*Stream) Fellows(_, world int) int { return world }

func (*Stream) Roams() bool { return true }

// streamSpan keeps long levels long. A share of all the time left would melt a
// 30-day level about as fast as a short one, since rewards land every minute.
const streamSpan = 90 * 60

func (*Stream) RewardSpan() int64 { return streamSpan }

func (*Stream) OwnLuck() bool { return true }

// maxGiftDrops caps the loot one gift bomb hands out.
const maxGiftDrops = 5

// OnStreamEvent is the first-cut mapping, tunable: a raid raises a world boss
// scaled to the raid, a sub or gift drops loot, a cheer, Super Chat or tip is
// a godsend weighted by its value, and a follow does nothing (too spammy).
func (*Stream) OnStreamEvent(ev StreamEvent) Effect {
	switch ev.Kind {
	case Raid:
		return Effect{Kind: WorldBoss, Scale: max(ev.Count, 0)}
	case Sub, Resub, Member:
		return Effect{Kind: LootDrop, Scale: 1}
	case Gift:
		return Effect{Kind: LootDrop, Scale: min(max(ev.Count, 1), maxGiftDrops)}
	case Cheer, SuperChat:
		if ev.Amount <= 0 {
			return Effect{}
		}
		return Effect{Kind: Godsend, Scale: ev.Amount}
	case Tip: // an amount we couldn't convert is still a tip
		return Effect{Kind: Godsend, Scale: max(ev.Amount, 0)}
	default:
		return Effect{}
	}
}

var (
	_ Ruleset = Classic{}
	_ Ruleset = (*Stream)(nil)
)
