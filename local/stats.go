package local

import (
	"maps"
	"sync"

	"rmask/core/engine"
	"rmask/llm/audit"
)

// Stats are counters since the service started. They hold no value, no
// placeholder and no credential: only counts by stable code or by kind.
type Stats struct {
	// Requests counts every request received.
	Requests uint64
	// Forwarded counts requests the upstream accepted (2xx) and whose
	// response was restored to the end.
	Forwarded uint64
	// Rejected counts every other request by its stable code: refusals
	// before forwarding ("forbidden", "not_found", "policy", ...), upstream
	// errors ("upstream_error") and aborted responses ("aborted").
	Rejected map[string]uint64
	// Masked counts masked values by kind.
	Masked map[string]uint64
	// Restored counts placeholders restored in responses; NotFound counts
	// placeholders in responses that matched no mapping (left as they are).
	Restored uint64
	NotFound uint64
}

type counters struct {
	mu sync.Mutex
	s  Stats
}

func (c *counters) init() {
	c.s.Rejected = make(map[string]uint64)
	c.s.Masked = make(map[string]uint64)
}

func (c *counters) record(e *audit.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.s.Requests++
	if e.Decision == "forward" && e.Reason == "ok" {
		c.s.Forwarded++
	} else {
		c.s.Rejected[e.Reason]++
	}
	for kind, n := range e.Hits {
		if n > 0 {
			if !engine.ValidKind(kind) {
				kind = "OTHER"
			}
			c.s.Masked[kind] += uint64(n)
		}
	}
	for _, n := range e.Restored {
		c.s.Restored += uint64(max(n, 0))
	}
	for _, n := range e.NotFound {
		c.s.NotFound += uint64(max(n, 0))
	}
}

// Stats returns a copy of the counters.
func (s *Service) Stats() Stats {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	out := s.stats.s
	out.Rejected = maps.Clone(out.Rejected)
	out.Masked = maps.Clone(out.Masked)
	return out
}
