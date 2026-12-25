package game

import (
	"context"
	"strings"
	"testing"
)

// Losing levels on stream clears the wounds they were carrying: against the health
// of a level 0 hero, they'd take hours to mend.
func TestLosingLevelsClearsWounds(t *testing.T) {
	ctx := context.Background()
	drop := map[string]func(m *Manager, key string){
		"rebirth":  func(m *Manager, key string) { _, _ = m.reborn(ctx, "hero0", key) },
		"setlevel": func(m *Manager, key string) { m.setLevel(ctx, key, 0) },
	}
	for how, fn := range drop {
		for _, c := range []struct {
			rules Ruleset
			down  bool
		}{{&Stream{}, false}, {Classic{}, true}} {
			m, _ := paceWorld(1, c.rules)
			key := m.snapshot()[0].key
			for f, v := range map[string]int64{"level": 80, "dmg": 200, "poison": 3} {
				_ = m.store.HSet(ctx, sheetKey(key), f, v)
			}
			fn(m, key)
			sheet, _ := m.store.HGetAll(ctx, sheetKey(key))
			if sheet["level"] != 0 || isDowned(sheet, "") != c.down || poisoned(sheet) != c.down {
				t.Errorf("%s on %s: level %d, downed %v, poisoned %v; want 0, %v, %v",
					how, c.rules.Name(), sheet["level"], isDowned(sheet, ""), poisoned(sheet), c.down, c.down)
			}
		}
	}
	// going up a level by hand isn't a cure
	m, _ := paceWorld(1, &Stream{})
	key := m.snapshot()[0].key
	_ = m.store.HSet(ctx, sheetKey(key), "dmg", 3)
	m.setLevel(ctx, key, 10)
	if sheet, _ := m.store.HGetAll(ctx, sheetKey(key)); sheet["dmg"] != 3 {
		t.Errorf("dmg = %d after going up; want 3 still", sheet["dmg"])
	}
}

// The last one out of a guild on stream takes what's in the vault. Anyone before
// them leaves it there.
func TestLastOneOutTakesTheVault(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		rules Ruleset
		want  int64
	}{{&Stream{}, 1000}, {Classic{}, 0}} {
		m, _ := paceWorld(2, c.rules)
		m.guilds = &guildBook{Guilds: map[string]*guild{"g": {Name: "g", Founder: "net|hero0", Members: []string{"net|hero0", "net|hero1"}, Vault: 1000}}}
		gold := func(key string) int64 {
			s, _ := m.store.HGetAll(ctx, sheetKey(key))
			return s["gold"]
		}
		first := m.guildLeave(ctx, "hero0", "net|hero0")
		if gold("net|hero0") != 0 || strings.Contains(first, "vault") {
			t.Errorf("%s: the first out has %dg: %s", c.rules.Name(), gold("net|hero0"), first)
		}
		last := m.guildLeave(ctx, "hero1", "net|hero1")
		if gold("net|hero1") != c.want || strings.Contains(last, "1000g") != (c.want > 0) {
			t.Errorf("%s: the last out has %dg, want %d: %s", c.rules.Name(), gold("net|hero1"), c.want, last)
		}
	}
}
