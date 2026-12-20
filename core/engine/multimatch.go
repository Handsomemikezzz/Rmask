package engine

// valueMatcher is a byte-oriented Aho-Corasick matcher. Rmask uses byte
// offsets, so matching bytes preserves the existing indexing and UTF-8 values.
type valueMatcher struct {
	patterns []string
	nodes    []valueMatcherNode
}

type valueMatcherNode struct {
	next map[byte]int
	fail int
	out  []int
}

func newValueMatcher(values []string) *valueMatcher {
	patterns := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			patterns = append(patterns, value)
		}
	}
	if len(patterns) == 0 {
		return nil
	}

	m := &valueMatcher{patterns: patterns, nodes: []valueMatcherNode{{next: map[byte]int{}}}}
	for id, pattern := range patterns {
		state := 0
		for i := 0; i < len(pattern); i++ {
			next, ok := m.nodes[state].next[pattern[i]]
			if !ok {
				next = len(m.nodes)
				m.nodes = append(m.nodes, valueMatcherNode{next: map[byte]int{}})
				m.nodes[state].next[pattern[i]] = next
			}
			state = next
		}
		m.nodes[state].out = append(m.nodes[state].out, id)
	}

	queue := make([]int, 0, len(m.nodes))
	for _, child := range m.nodes[0].next {
		queue = append(queue, child)
	}
	for head := 0; head < len(queue); head++ {
		state := queue[head]
		for b, child := range m.nodes[state].next {
			queue = append(queue, child)
			failure := m.nodes[state].fail
			for {
				if next, ok := m.nodes[failure].next[b]; ok && next != child {
					failure = next
					break
				}
				if failure == 0 {
					break
				}
				failure = m.nodes[failure].fail
			}
			m.nodes[child].fail = failure
			m.nodes[child].out = append(m.nodes[child].out, m.nodes[failure].out...)
		}
	}
	return m
}

func (m *valueMatcher) scan(text string, visit func(value string, start, end int) bool) bool {
	if m == nil {
		return true
	}
	state := 0
	for end := 1; end <= len(text); end++ {
		for {
			if next, ok := m.nodes[state].next[text[end-1]]; ok {
				state = next
				break
			}
			if state == 0 {
				break
			}
			state = m.nodes[state].fail
		}
		for _, id := range m.nodes[state].out {
			value := m.patterns[id]
			if !visit(value, end-len(value), end) {
				return false
			}
		}
	}
	return true
}
