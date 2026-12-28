package irc

import "time"

// SetRejoin changes how long a kick keeps us out, and returns what puts it back.
func SetRejoin(delay, cooldown time.Duration) (restore func()) {
	d, c := rejoinDelay, rejoinCooldown
	rejoinDelay, rejoinCooldown = delay, cooldown
	return func() { rejoinDelay, rejoinCooldown = d, c }
}

// SetRecheck changes how often channels are looked at again, and returns what
// puts it back.
func SetRecheck(every time.Duration) (restore func()) {
	e, g := recheckEvery, recheckGap
	recheckEvery, recheckGap = every, every
	return func() { recheckEvery, recheckGap = e, g }
}
