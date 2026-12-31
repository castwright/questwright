package youtube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
	_ "time/tzdata" // YouTube's day is Pacific, wherever we run

	"github.com/castwright/questwright/internal/adapter"
)

// What calls cost, in units, from
// https://developers.google.com/youtube/v3/determine_quota_cost.
const (
	costLookup = 1 // a channel, or the broadcast it has on
	costRead   = 5
	costReply  = 20

	defaultDailyQuota = 10_000
)

const (
	// spreadOver is how long the units left are made to last, or until they're
	// reset if that's sooner.
	spreadOver = 12 * time.Hour
	// maxReadGap is the longest we leave a chat unread while there's anything
	// left to read it with.
	maxReadGap = 5 * time.Minute
)

// errQuota is a call we didn't make because the day's units are gone, or set
// aside for something that matters more.
var errQuota = errors.New("the day's YouTube quota is used up")

var pacific = func() *time.Location {
	l, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		panic(err) // it's built in
	}
	return l
}()

// quota counts what we spend of a Google Cloud project's daily units. Every
// channel shares them. Reading chat stops at 90 % and replies take 25 % at most,
// so there's always something left to notice a stream starting or ending.
type quota struct {
	daily int64
	log   *slog.Logger
	now   func() time.Time

	saving sync.Mutex // one save at a time, the last one last

	mu      sync.Mutex
	mem     adapter.Memory // nil keeps the count here only
	loaded  bool
	day     string
	used    int64
	replies int64 // units of used that went on replies
	out     bool  // YouTube itself says there's nothing left today
	reading int   // chats being read
	follows int   // broadcasts being followed without their chat
	told    bool  // said today that replies have stopped
}

const quotaKey = "quota"

func newQuota(daily int64, log *slog.Logger) *quota {
	return &quota{daily: daily, log: log, now: time.Now}
}

func (q *quota) readMax() int64  { return q.daily * 9 / 10 }
func (q *quota) replyMax() int64 { return q.daily / 4 }

// today starts the count over when YouTube does; the caller holds q.mu.
func (q *quota) today() {
	if d := q.now().In(pacific).Format(time.DateOnly); d != q.day {
		q.day, q.used, q.replies, q.out, q.told = d, 0, 0, false, false
	}
}

// load adds what the store says was spent today before we started. It's tried
// again until the store answers.
func (q *quota) load(ctx context.Context) {
	q.saving.Lock()
	defer q.saving.Unlock()
	q.mu.Lock()
	mem, done := q.mem, q.loaded
	q.mu.Unlock()
	if mem == nil || done {
		return
	}
	s, err := mem.GetStr(ctx, quotaKey)
	if err != nil {
		q.log.Warn("couldn't read how much YouTube quota is spent; counting from here for now", "err", err)
		return
	}
	var day string
	var used, replies int64
	if s != "" {
		if _, err := fmt.Sscan(s, &day, &used, &replies); err != nil {
			q.log.Warn("the saved YouTube quota count makes no sense; starting over", "saved", s)
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.loaded = true
	q.today()
	if day == q.day {
		q.used += used
		q.replies += replies
	}
}

// spend counts a call about to be made, or says errQuota if it shouldn't be.
func (q *quota) spend(ctx context.Context, cost int64) error {
	q.load(ctx)
	q.mu.Lock()
	q.today()
	limit := q.daily
	switch cost {
	case costRead:
		limit = q.readMax()
	case costReply:
		limit = min(q.readMax(), q.used-q.replies+q.replyMax())
	}
	if q.out || q.used+cost > limit {
		q.mu.Unlock()
		return errQuota
	}
	q.used += cost
	if cost == costReply {
		q.replies += cost
	}
	q.mu.Unlock()
	q.save(ctx)
	return nil
}

func (q *quota) save(ctx context.Context) {
	q.saving.Lock()
	defer q.saving.Unlock()
	q.mu.Lock()
	mem, s := q.mem, fmt.Sprintf("%s %d %d", q.day, q.used, q.replies)
	if !q.loaded {
		mem = nil // or we'd write over what was spent before
	}
	q.mu.Unlock()
	if mem == nil {
		return
	}
	if err := mem.SetStr(ctx, quotaKey, s); err != nil && ctx.Err() == nil {
		q.log.Warn("couldn't save how much YouTube quota is spent", "err", err)
	}
}

// refused notes YouTube's own word that the units are gone. Something else may
// be using the same project. It isn't saved, so a restart asks again.
func (q *quota) refused(err error) {
	var ae *apiError
	if !errors.As(err, &ae) || ae.Status != http.StatusForbidden || ae.Reason != "quotaExceeded" && ae.Reason != "dailyLimitExceeded" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.today()
	if !q.out {
		q.out = true
		q.log.Warn("YouTube says the day's quota is gone; not asking again until it resets", "counted", q.used, "daily_quota", q.daily)
	}
}

// canRead reports whether there's enough left to read a chat.
func (q *quota) canRead() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.today()
	return !q.out && q.used+costRead <= q.readMax()
}

// readGap is how long to leave between reads of one chat, so that what's left
// lasts all of them.
func (q *quota) readGap() time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.today()
	left := (q.readMax() - q.used) / costRead
	if left <= 0 {
		return 0 // the next read's turned down, and we do without
	}
	over := min(spreadOver, untilReset(q.now()))
	return min(over*time.Duration(max(q.reading, 1))/time.Duration(left), maxReadGap)
}

// followGap is readGap for a broadcast whose chat isn't read. Each look is two
// lookups, which may use what reading can't.
func (q *quota) followGap() time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.today()
	left := (q.daily - q.used) / (2 * costLookup)
	if left <= 0 {
		return 0
	}
	over := min(spreadOver, untilReset(q.now()))
	return min(over*time.Duration(max(q.follows, 1))/time.Duration(left), maxReadGap)
}

// followingOne adds to the broadcasts being followed, or takes one off.
func (q *quota) followingOne(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.follows += n
}

// readingOne adds to the chats being read, or takes one off.
func (q *quota) readingOne(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reading += n
}

// firstTold reports whether this is the first reply turned down today.
func (q *quota) firstTold() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	first := !q.told
	q.told = true
	return first
}

// untilReset is how long until midnight Pacific, when the units come back.
func untilReset(now time.Time) time.Duration {
	p := now.In(pacific)
	return time.Date(p.Year(), p.Month(), p.Day()+1, 0, 0, 0, 0, pacific).Sub(now)
}

// wait waits for the units to come back. It returns false if ctx ends first.
func (q *quota) wait(ctx context.Context) bool {
	return sleep(ctx, untilReset(q.now())+time.Minute) // clocks differ
}
