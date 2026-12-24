package publicapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/castwright/questwright/game"
)

// The answers v1 gives. Adding a field is fine. Renaming one, removing one or
// changing what it means takes a v2.

// page is one part of a list.
type page[T any] struct {
	Items  []T  `json:"items"`
	Total  int  `json:"total"`
	Limit  int  `json:"limit"`
	Offset int  `json:"offset"`
	Next   *int `json:"next_offset"` // null on the last page
}

// Channel is one stream a world plays on.
type Channel struct {
	Platform string `json:"platform"` // twitch, youtube or kick
	Channel  string `json:"channel"`  // login, channel ID or slug
}

type worldRow struct {
	ID       string    `json:"id"`
	Ruleset  string    `json:"ruleset"`
	Live     bool      `json:"live"`
	Online   int       `json:"online"` // heroes online now
	Channels []Channel `json:"channels"`
}

type worldView struct {
	worldRow
	Heroes  int           `json:"heroes"` // heroes on the leaderboard
	Boss    *bossView     `json:"boss"`
	Quest   *questView    `json:"quest"`
	Event   *eventView    `json:"event"`
	Weather []weatherView `json:"weather"`
}

type bossView struct {
	Name    string `json:"name"`
	HP      int64  `json:"hp"`
	MaxHP   int64  `json:"max_hp"`
	Players int    `json:"players"`
	TopName string `json:"top_name"`
	TopDmg  int64  `json:"top_dmg"`
}

type questView struct {
	Kind     string   `json:"kind"`
	Desc     string   `json:"desc"`
	Members  []string `json:"members"`
	Deadline int64    `json:"deadline"`
	X        int      `json:"x"`
	Y        int      `json:"y"`
	X1       int      `json:"x1"`
	Y1       int      `json:"y1"`
	X2       int      `json:"x2"`
	Y2       int      `json:"y2"`
	Stage    int      `json:"stage"`
	MapSize  int      `json:"map_size"`
	Target   int64    `json:"target"`
	Progress int64    `json:"progress"`
}

type eventView struct {
	Name string `json:"name"`
	Desc string `json:"desc"`
	Left int64  `json:"left"`
}

type weatherView struct {
	Biome string `json:"biome"`
	Kind  string `json:"kind"`
}

type heroRow struct {
	Rank   int    `json:"rank"`
	Key    string `json:"key"` // the public ID
	Name   string `json:"name"`
	Level  int64  `json:"level"`
	Class  string `json:"class"`
	Race   string `json:"race"`
	Online bool   `json:"online"`
}

type heroView struct {
	heroRow
	TTL        int64         `json:"ttl"`
	Rebirths   int64         `json:"rebirths"`
	HP         int64         `json:"hp"`
	MaxHP      int64         `json:"max_hp"`
	Power      int64         `json:"power"`
	Gold       int64         `json:"gold"`
	Kills      int64         `json:"kills"`
	DuelWins   int64         `json:"duel_wins"`
	Title      string        `json:"title"`
	Align      string        `json:"align"`
	Pet        string        `json:"pet"`
	Mount      string        `json:"mount"`
	Guild      string        `json:"guild"`
	X          int           `json:"x"`
	Y          int           `json:"y"`
	Biome      string        `json:"biome"`
	Location   string        `json:"location"`
	Items      []itemView    `json:"items"`
	Abilities  []abilityView `json:"abilities"`
	Feats      []string      `json:"feats"`
	Species    int           `json:"species"`
	SpeciesAll int           `json:"species_all"`
}

type itemView struct {
	Slot   string   `json:"slot"`
	Level  int64    `json:"level"`
	Rarity string   `json:"rarity"`
	Name   string   `json:"name"`
	Affix  []string `json:"affix"`
}

type abilityView struct {
	Name  string `json:"name"`
	Score int64  `json:"score"`
	Mod   int64  `json:"mod"`
}

type feedRow struct {
	Ts   int64  `json:"ts"`
	Text string `json:"text"`
}

func newWorldRow(w World) worldRow {
	return worldRow{
		ID: w.ID, Ruleset: w.Ruleset, Live: w.Live, Online: len(w.Game.Online()),
		Channels: list(w.Channels),
	}
}

// list is s, but never null in JSON.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// worlds isn't kept: it reads nothing from the store, and this way a new world
// shows up at once.
func (a *API) worlds(r *http.Request) (answer, error) {
	s, err := readSpan(r)
	if err != nil {
		return answer{}, err
	}
	all := slices.Clone(a.c.Worlds.PublicWorlds())
	slices.SortFunc(all, func(x, y World) int { return strings.Compare(x.ID, y.ID) })
	rows := []worldRow{}
	for _, w := range cut(all, s) {
		rows = append(rows, newWorldRow(w))
	}
	return encode(newPage(rows, len(all), s))
}

func (a *API) world(r *http.Request) (answer, error) {
	w, err := a.findWorld(r)
	if err != nil {
		return answer{}, err
	}
	return a.kept(r, w, "world", func(ctx context.Context) (any, error) {
		ro, err := a.roster(r, w)
		if err != nil {
			return nil, err
		}
		out := worldView{worldRow: newWorldRow(w), Heroes: len(ro.heroes), Weather: []weatherView{}}
		boss, err := game.ReadWorldBoss(ctx, w.Store)
		if err != nil {
			return nil, err
		}
		if boss != nil {
			out.Boss = &bossView{
				Name: boss.Name, HP: boss.HP, MaxHP: boss.MaxHP,
				Players: boss.Players, TopName: boss.TopName, TopDmg: boss.TopDmg,
			}
		}
		q, err := game.ReadQuest(ctx, w.Store)
		if err != nil {
			return nil, err
		}
		if q != nil {
			out.Quest = &questView{
				Kind: q.Kind, Desc: q.Desc, Members: list(q.Members), Deadline: q.Deadline,
				X: q.X, Y: q.Y, X1: q.X1, Y1: q.Y1, X2: q.X2, Y2: q.Y2,
				Stage: q.Stage, MapSize: q.MapSize, Target: q.Target, Progress: q.Progress,
			}
		}
		ev, err := game.ReadWorldEvent(ctx, w.Store, a.c.Now().Unix())
		if err != nil {
			return nil, err
		}
		if ev != nil {
			out.Event = &eventView{Name: ev.Name, Desc: ev.Desc, Left: ev.Left}
		}
		sky, err := game.ReadWeather(ctx, w.Store)
		if err != nil {
			return nil, err
		}
		for _, b := range sky {
			out.Weather = append(out.Weather, weatherView{Biome: b.Biome, Kind: b.Kind})
		}
		return out, nil
	})
}

// newHeroRow reads the hero at index i of a roster. When it's false, there's
// no hero there any more.
func newHeroRow(ctx context.Context, w World, ref game.HeroRef, i int) (heroRow, bool) {
	b, ok := game.ReadBrief(ctx, w.Store, ref.Key)
	if !ok {
		return heroRow{}, false
	}
	if b.Name == "" {
		b.Name = "Hero" // the key is the only other name there is, and it's private
	}
	return heroRow{
		Rank: i + 1, Key: ref.ID, Name: b.Name, Level: b.Level, Class: b.Class, Race: b.Race,
		Online: w.Game.IsOnline(ref.Key),
	}, true
}

// readable tells a hero who has gone from a store that isn't answering, which
// look the same from a hero's sheet.
func readable(ctx context.Context, w World) error {
	_, err := game.ReadHeroRefs(ctx, w.Store)
	return err
}

func (a *API) leaderboard(r *http.Request) (answer, error) {
	w, err := a.findWorld(r)
	if err != nil {
		return answer{}, err
	}
	s, err := readSpan(r)
	if err != nil {
		return answer{}, err
	}
	return a.kept(r, w, "leaderboard "+s.String(), func(ctx context.Context) (any, error) {
		ro, err := a.roster(r, w)
		if err != nil {
			return nil, err
		}
		rows, want := []heroRow{}, cut(ro.heroes, s)
		for i, ref := range want {
			if row, ok := newHeroRow(ctx, w, ref, s.offset+i); ok {
				rows = append(rows, row)
			}
		}
		if len(rows) < len(want) {
			if err := readable(ctx, w); err != nil {
				return nil, err
			}
		}
		return newPage(rows, len(ro.heroes), s), nil
	})
}

func (a *API) hero(r *http.Request) (answer, error) {
	w, err := a.findWorld(r)
	if err != nil {
		return answer{}, err
	}
	ro, err := a.roster(r, w)
	if err != nil {
		return answer{}, err
	}
	i, ok := ro.byID[r.PathValue("hero")]
	if !ok {
		return answer{}, errNoHero
	}
	ref := ro.heroes[i]
	return a.kept(r, w, "hero "+ref.ID, func(ctx context.Context) (any, error) {
		row, ok := newHeroRow(ctx, w, ref, i)
		var c game.CharView
		if ok {
			c, ok = game.ReadChar(ctx, w.Store, ref.Key)
		}
		if !ok {
			if err := readable(ctx, w); err != nil {
				return nil, err
			}
			return nil, errNoHero
		}
		out := heroView{
			heroRow: row, TTL: c.TTL, Rebirths: c.Rebirths, HP: c.HP, MaxHP: c.MaxHP, Power: c.Power,
			Gold: c.Gold, Kills: c.Kills, DuelWins: c.DuelWins, Title: c.Title, Align: c.Align,
			Pet: c.Pet, Mount: c.Mount, Guild: c.Guild, X: c.X, Y: c.Y, Biome: c.Biome, Location: c.Location,
			Items: []itemView{}, Abilities: []abilityView{}, Feats: list(c.Feats),
			Species: c.Species, SpeciesAll: c.SpeciesAll,
		}
		for _, it := range c.Items {
			out.Items = append(out.Items, itemView{
				Slot: it.Slot, Level: it.Level, Rarity: it.Rarity, Name: it.Name, Affix: list(it.Affix),
			})
		}
		for _, ab := range c.Abilities {
			out.Abilities = append(out.Abilities, abilityView{Name: ab.Name, Score: ab.Score, Mod: ab.Mod})
		}
		return out, nil
	})
}

// feedLines is more than the game keeps, so it means all of them.
const feedLines = 1000

func (a *API) feed(r *http.Request) (answer, error) {
	w, err := a.findWorld(r)
	if err != nil {
		return answer{}, err
	}
	s, err := readSpan(r)
	if err != nil {
		return answer{}, err
	}
	return a.kept(r, w, "feed "+s.String(), func(ctx context.Context) (any, error) {
		all, err := game.ReadFeed(ctx, w.Store, feedLines)
		if err != nil {
			return nil, err
		}
		rows := []feedRow{}
		for _, e := range cut(all, s) {
			rows = append(rows, feedRow{Ts: e.Ts, Text: e.Text})
		}
		return newPage(rows, len(all), s), nil
	})
}
