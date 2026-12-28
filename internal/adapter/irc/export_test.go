package irc

import "time"

// SetRejoin changes how long a kick keeps us out, and returns what puts it back.
func SetRejoin(delay, cooldown time.Duration) (restore func()) {
	d, c := rejoinDelay, rejoinCooldown
	rejoinDelay, rejoinCooldown = delay, cooldown
	return func() { rejoinDelay, rejoinCooldown = d, c }
}
