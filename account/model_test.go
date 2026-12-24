package account

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// model is who ought to be together, worked out without any keys: identities
// with the same number share an account.
type model struct {
	m     *Manager
	h     *fakeHeroes
	rng   *rand.Rand
	group map[string]int
	names map[string]int    // password account → its group, deadName once it's merged away
	kept  map[string]string // the last key each identity had to itself, unless others have it now
	next  int
	codes []*modelCode
	log   []string
	pw    string // "pw", hashed
}

type modelCode struct {
	code  string
	group int
	dead  bool // somebody has left since
}

const deadName = -1

var modelIDs = []string{tw, dc, yt, "kick|4", "libera|eve"}

func (w *model) logf(format string, a ...any) { w.log = append(w.log, fmt.Sprintf(format, a...)) }

func (w *model) fresh() int { w.next++; return w.next }

func (w *model) mates(id string) []string {
	return slices.DeleteFunc(slices.Clone(modelIDs), func(x string) bool { return w.group[x] != w.group[id] })
}

// split takes id out of its group and puts it in another.
func (w *model) split(id string, to int) {
	for _, c := range w.codes {
		c.dead = c.dead || c.group == w.group[id]
	}
	w.group[id] = to
}

// merge puts two groups together on the account at survivor.
func (w *model) merge(a, b int, survivor string) {
	for _, id := range modelIDs {
		if w.group[id] == b {
			w.group[id] = a
		}
	}
	for name, g := range w.names {
		if g == a || g == b {
			w.names[name] = deadName
			if name == survivor {
				w.names[name] = a
			}
		}
	}
	for _, c := range w.codes {
		if c.group == b {
			c.group = a
		}
	}
}

// step does one thing at random and returns who it's allowed to have moved.
func (w *model) step() (moved []string, err error) {
	ctx := context.Background()
	x, y := modelIDs[w.rng.Intn(len(modelIDs))], modelIDs[w.rng.Intn(len(modelIDs))]
	switch w.rng.Intn(9) {
	case 0:
		w.logf("%s signs in", x)
		_, err := w.m.SignIn(ctx, x, "n")
		return nil, err
	case 1: // on the web, x links y
		moved = append(w.mates(x), w.mates(y)...)
		acct, err := w.m.SignIn(ctx, x, "n")
		if err != nil {
			return nil, err
		}
		p, err := w.m.PlanLink(ctx, acct, y)
		if err == nil {
			err = w.m.Link(ctx, p)
		}
		w.logf("%s links %s: survivor %q, err %v", x, y, p.Survivor, err)
		if err == nil {
			w.merge(w.group[x], w.group[y], p.Survivor)
		} else if errors.Is(err, ErrAlreadyLinked) != (w.group[x] == w.group[y]) {
			return nil, fmt.Errorf("linking says %w", err)
		}
		return moved, nil
	case 2, 3:
		from := resolve(w.m, x)
		_, hasPassword := w.names[from]
		say(w.m, x, "!unlink")
		w.logf("%s unlinks from %s", x, from)
		if len(w.mates(x)) > 1 || hasPassword {
			w.split(x, w.fresh())
			if home, on := w.kept[x], resolve(w.m, x); home != "" && home != from && on != home {
				return nil, fmt.Errorf("%s is on %s, but %s was theirs alone", x, on, home)
			}
			return []string{x}, nil
		}
	case 4:
		acct, err := w.m.SignIn(ctx, x, "n")
		if err != nil {
			return nil, err
		}
		code, _, err := w.m.NewLinkCode(ctx, acct, x)
		w.logf("%s gets code %d for %s", x, len(w.codes), acct)
		w.codes = append(w.codes, &modelCode{code: code, group: w.group[x]})
		return nil, err
	case 5:
		if len(w.codes) == 0 {
			return nil, nil
		}
		i := w.rng.Intn(len(w.codes))
		c, before := w.codes[i], resolve(w.m, y)
		theirs := slices.DeleteFunc(slices.Clone(modelIDs), func(id string) bool { return w.group[id] != c.group })
		say(w.m, y, "!link "+c.code+" confirm")
		w.logf("%s uses code %d: from %s to %s", y, i, before, resolve(w.m, y))
		if w.group[y] == c.group || len(theirs) == 0 || resolve(w.m, y) != resolve(w.m, theirs[0]) {
			return nil, nil // refused, and check makes sure nothing moved
		}
		if c.dead {
			return nil, fmt.Errorf("code %d worked after somebody left", i)
		}
		moved = append(theirs, w.mates(y)...)
		w.merge(c.group, w.group[y], resolve(w.m, y))
		return moved, nil
	case 6:
		name := []string{"ann", "bob"}[w.rng.Intn(2)]
		if _, taken := w.names[name]; taken || w.m.linkedTo(x) != "" {
			return nil, nil
		}
		if err := w.m.store.SetStr(ctx, pwKey(name), w.pw); err != nil {
			return nil, err
		}
		if _, err := w.m.join(ctx, x, name, w.pw); err != nil { // !register, without its slow hash
			return nil, err
		}
		w.logf("%s registers %s", x, name)
		w.group[x] = w.fresh()
		w.names[name] = w.group[x]
		return []string{x}, nil
	case 7:
		name := []string{"ann", "bob"}[w.rng.Intn(2)]
		say(w.m, x, "!link "+name+" pw")
		w.logf("%s uses the password of %s: on %s", x, name, resolve(w.m, x))
		if g, ok := w.names[name]; ok && g != deadName && g != w.group[x] {
			w.split(x, g)
			return []string{x}, nil
		}
	case 8:
		w.h.levels[resolve(w.m, x)] = map[string]int64{"main": int64(w.rng.Intn(9) + 1)}
	}
	return nil, nil
}

func (m *Manager) linkedTo(ident string) string {
	acct, _ := m.store.GetStr(context.Background(), linkKey(ident))
	return acct
}

// Random signing in, linking, unlinking, codes and passwords. Two identities
// share a key exactly when the model says so, and nobody's key changes because
// of what somebody else did.
func TestAccountsMatchTheModel(t *testing.T) {
	const runs, steps = 300, 25
	pw, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for seed := range int64(runs) {
		m, _, h := newPlatformMgr()
		w := &model{m: m, pw: string(pw), h: h, rng: rand.New(rand.NewSource(seed)), group: map[string]int{}, names: map[string]int{}, kept: map[string]string{}}
		for _, id := range modelIDs {
			w.group[id] = w.fresh()
		}
		for range steps {
			was := map[string]string{}
			for _, id := range modelIDs {
				was[id] = resolve(m, id)
			}
			moved, err := w.step()
			if err == nil {
				err = w.check(was, moved)
			}
			w.keep()
			if err != nil {
				t.Fatalf("seed %d: %v\n  %s", seed, err, strings.Join(w.log, "\n  "))
			}
		}
	}
}

// keep notes who has a key to themselves now. Nobody else has any claim to it.
func (w *model) keep() {
	for _, id := range modelIDs {
		on := resolve(w.m, id)
		for other, key := range w.kept {
			if other != id && key == on {
				delete(w.kept, other)
			}
		}
		if _, hasPassword := w.names[on]; !hasPassword && len(w.mates(id)) == 1 {
			w.kept[id] = on
		}
	}
}

func (w *model) check(was map[string]string, moved []string) error {
	for _, a := range modelIDs {
		on := resolve(w.m, a)
		if on != was[a] && !slices.Contains(moved, a) {
			return fmt.Errorf("%s was on %s and is now on %s", a, was[a], on)
		}
		for _, b := range modelIDs {
			if other := resolve(w.m, b); (on == other) != (w.group[a] == w.group[b]) {
				return fmt.Errorf("%s is on %s and %s on %s, but the groups are %v", a, on, b, other, w.group)
			}
		}
	}
	return nil
}
