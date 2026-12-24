package account

import (
	"context"
	"errors"
	"slices"
)

// A password lets anyone who knows it onto the account, however often they're
// unlinked. Accounts from before web sign-in have one, and may need it: an IRC
// nick can't sign in on the web. So only somebody who has signed in there can
// remove it. They're proof that there's another way in.

var (
	// ErrNoPassword: the account hasn't got one, or it's been removed.
	ErrNoPassword = errors.New("that account has no password")
	// ErrSignInAgain: the session is from before sessions kept who signed in, so
	// it doesn't prove that anybody on the account can.
	ErrSignInAgain = errors.New("that session doesn't say who signed in")
)

// HasPassword reports whether acct has a password. It's for showing: a store that
// can't say is a no.
func (m *Manager) HasPassword(ctx context.Context, acct string) bool {
	hash, err := m.store.GetStr(ctx, pwKey(acct))
	return err == nil && hash != ""
}

// PasswordPlan is what removing an account's password will do: nobody else can
// get on with it, and everyone who's on stays.
type PasswordPlan struct {
	Account    string
	Identities []string // who stays, sorted

	by string // the identity whose session asked
}

// PlanRemovePassword works out what removing acct's password does, without doing
// it, for a web session on acct. by is the identity that signed in.
func (m *Manager) PlanRemovePassword(ctx context.Context, acct, by string) (PasswordPlan, error) {
	done, err := m.begin(ctx)
	if err != nil {
		return PasswordPlan{}, err
	}
	defer done()
	return m.planRemovePassword(ctx, acct, by)
}

// planRemovePassword is PlanRemovePassword for a caller that holds changing.
func (m *Manager) planRemovePassword(ctx context.Context, acct, by string) (PasswordPlan, error) {
	if by == "" {
		return PasswordPlan{}, ErrSignInAgain
	}
	acct, err := m.asker(ctx, acct, by)
	if err != nil {
		return PasswordPlan{}, err
	}
	if hash, err := m.store.GetStr(ctx, pwKey(acct)); err != nil {
		return PasswordPlan{}, err
	} else if hash == "" {
		return PasswordPlan{}, ErrNoPassword
	}
	ids, err := m.members(ctx, acct)
	return PasswordPlan{Account: acct, Identities: ids, by: by}, err
}

// RemovePassword carries out a plan from PlanRemovePassword, or returns
// ErrStalePlan if somebody has joined or left since.
func (m *Manager) RemovePassword(ctx context.Context, p PasswordPlan) error {
	done, err := m.begin(ctx)
	if err != nil {
		return err
	}
	defer done()
	now, err := m.planRemovePassword(ctx, p.Account, p.by)
	if err != nil {
		return err
	}
	if now.Account != p.Account || !slices.Equal(now.Identities, p.Identities) {
		return ErrStalePlan
	}
	if err := m.store.Del(ctx, pwKey(p.Account)); err != nil {
		return err
	}
	m.log.Info("password removed", "account", p.Account, "by", p.by)
	return nil
}
