package main

import (
	"strings"
	"sync"
)

// coldFilter watches serial output for cold-extrusion prevention messages.
type coldFilter struct {
	mu      sync.Mutex
	cb      func(bool)
	blocked bool
}

func newColdFilter(cb func(bool)) *coldFilter {
	return &coldFilter{cb: cb}
}

func (c *coldFilter) OnLog(text string) {
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "cold extrusion prevented") {
			c.setBlocked(true)
		}
	}
}

func (c *coldFilter) setBlocked(blocked bool) {
	c.mu.Lock()
	changed := blocked != c.blocked
	c.blocked = blocked
	cb := c.cb
	c.mu.Unlock()
	if changed && cb != nil {
		cb(blocked)
	}
}
