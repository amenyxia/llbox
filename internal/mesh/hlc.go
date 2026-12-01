package mesh

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Clock is a hybrid logical clock. Stamps are fixed-width text
// "<wall ms, 15 digits>.<counter, 6 digits>" so they sort as strings, stay
// close to wall time, and never go backwards on a node, even when its clock
// does or a peer's clock runs ahead.
type Clock struct {
	mu      sync.Mutex
	wall    int64
	counter int64
	Now     func() time.Time // nil = time.Now
}

// maxSkew bounds how far ahead of our wall clock a remote stamp may pull
// us, so one node with a wildly wrong clock can't poison the mesh forever.
const maxSkew = 24 * time.Hour

// Stamp returns a new stamp, strictly greater than any issued or observed.
func (c *Clock) Stamp() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now > c.wall {
		c.wall, c.counter = now, 0
	} else {
		c.counter++
	}
	return format(c.wall, c.counter)
}

// Observe merges a stamp received from a peer.
func (c *Clock) Observe(stamp string) {
	w, n, ok := ParseStamp(stamp)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if w > c.now()+maxSkew.Milliseconds() {
		return
	}
	if w > c.wall || (w == c.wall && n > c.counter) {
		c.wall, c.counter = w, n
	}
}

func (c *Clock) now() int64 {
	if c.Now != nil {
		return c.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func format(wall, counter int64) string { return fmt.Sprintf("%015d.%06d", wall, counter) }

// ParseStamp splits a stamp into wall ms and counter.
func ParseStamp(s string) (wall, counter int64, ok bool) {
	a, b, found := strings.Cut(s, ".")
	if !found || len(a) != 15 || len(b) != 6 || !digits(a) || !digits(b) {
		return 0, 0, false
	}
	w, err1 := strconv.ParseInt(a, 10, 64)
	n, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil || w < 0 || n < 0 {
		return 0, 0, false
	}
	return w, n, true
}

// digits reports whether s is ASCII digits only (no sign), so string order
// matches numeric order.
func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Newer reports whether stamp (h1, o1) wins over (h2, o2): higher HLC, ties
// broken by origin node id so every node resolves the same way.
func Newer(h1, o1, h2, o2 string) bool {
	if h1 != h2 {
		return h1 > h2
	}
	return o1 > o2
}
