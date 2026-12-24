package server

import (
	"fmt"
	"slices"
	"strings"

	"github.com/castwright/questwright/chat"
)

// AdminConfig names one of a world's admins. Never by nick or display name,
// which anyone can take.
type AdminConfig struct {
	Network string `yaml:"network"` // the adapter's name
	// Account is what the platform verifies: a user ID on Twitch, Kick and
	// Discord, a channel ID on YouTube, a services account on IRC.
	Account string `yaml:"account"`
}

func (c *Config) validateAdmins() error {
	types := c.adapterTypes()
	for _, w := range c.Worlds {
		for i, a := range w.Admins {
			if err := a.validate(w, types); err != nil {
				return fmt.Errorf("worlds (%s): admins[%d]: %w", w.ID, i, err)
			}
		}
	}
	return nil
}

// validate also catches a name where an ID belongs. It would never match, and
// nothing else would say why.
func (a AdminConfig) validate(w WorldConfig, types map[string]string) error {
	typ, known := types[a.Network]
	switch {
	case a.Network == "":
		return fmt.Errorf("network is required (account %q)", a.Account)
	case !known:
		return fmt.Errorf("no adapter named %q", a.Network)
	case strings.TrimSpace(a.Account) == "":
		return fmt.Errorf("account is required (network %q)", a.Network)
	case !slices.ContainsFunc(w.Channels, func(b ChannelBinding) bool { return b.Network == a.Network }):
		return fmt.Errorf("account %q: this world has no channel on %q", a.Account, a.Network)
	}
	switch typ {
	case "twitch", "kick", "discord":
		if strings.Trim(a.Account, "0123456789") != "" {
			return fmt.Errorf("account %q: want the numeric user ID, not a name", a.Account)
		}
	case "youtube":
		if !strings.HasPrefix(a.Account, "UC") {
			return fmt.Errorf("account %q: want the channel ID (UC…), not a handle", a.Account)
		}
	default:
		if a.Account == "*" || strings.ContainsAny(a.Account, " \t\r\n") { // IRC writes * for "not logged in"
			return fmt.Errorf("account %q: want a services account name", a.Account)
		}
	}
	return nil
}

// adminCheck reports whether a message is from one of admins. One with no
// verified account never is. types maps networks to their adapter types.
func adminCheck(admins []AdminConfig, types map[string]string) func(chat.Message) bool {
	key := func(network, account string) AdminConfig {
		if types[network] == "irc" { // services ignore case; YouTube IDs don't
			account = strings.ToLower(account)
		}
		return AdminConfig{Network: network, Account: account}
	}
	allowed := make(map[AdminConfig]bool, len(admins))
	for _, a := range admins {
		allowed[key(a.Network, a.Account)] = true
	}
	return func(msg chat.Message) bool {
		return msg.Account != "" && allowed[key(msg.Network, msg.Account)]
	}
}
