package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrJSON     = errors.New("protocol: invalid JSON")
	ErrJSONSize = errors.New("protocol: JSON structure exceeds limit")
)

const (
	maxJSONNodes = 200000
	maxJSONDepth = 256
)

type Span struct{ Start, End int }

type member struct {
	key, value *node
}

type node struct {
	span Span
	kind byte
	text string
	bad  bool
	obj  []member
	arr  []*node
}

func (n *node) get(key string) *node {
	if n != nil {
		for _, m := range n.obj {
			if !m.key.bad && m.key.text == key {
				return m.value
			}
		}
	}
	return nil
}

// unique is used for upstream control fields. Ambiguous envelopes are never
// used as authorization or continuation metadata.
func (n *node) unique() bool {
	seen := make(map[string]bool, len(n.obj))
	for _, m := range n.obj {
		if m.key.bad || seen[m.key.text] {
			return false
		}
		seen[m.key.text] = true
	}
	return true
}

func (n *node) str() string {
	if n != nil && n.kind == '"' && !n.bad {
		return n.text
	}
	return ""
}

func (n *node) index() (int, bool) {
	if n == nil || n.kind != 'n' {
		return 0, false
	}
	i, err := strconv.Atoi(n.text)
	return i, err == nil && i >= 0
}

type document struct {
	raw   []byte
	root  *node
	edits map[Span][]byte
}

type parser struct {
	raw    []byte
	at     int
	strict bool
	bad    bool
	count  int
}

func parse(raw []byte, strict bool) (*document, error) {
	// json.Valid checks the grammar (including trailing data and depth).
	// It accepts malformed Unicode, which stringToken checks separately.
	if !json.Valid(raw) || strict && !utf8.Valid(raw) {
		return nil, ErrJSON
	}
	p := parser{raw: raw, strict: strict}
	root := p.value(0)
	if root == nil {
		return nil, ErrJSONSize
	}
	if p.bad {
		return nil, ErrJSON
	}
	return &document{raw: raw, root: root}, nil
}

func (p *parser) space() {
	for p.at < len(p.raw) && bytes.IndexByte([]byte(" \r\n\t"), p.raw[p.at]) >= 0 {
		p.at++
	}
}

func (p *parser) value(depth int) *node {
	if p.count >= maxJSONNodes || depth > maxJSONDepth {
		return nil
	}
	p.count++
	p.space()
	start := p.at
	n := &node{kind: p.raw[start]}
	switch n.kind {
	case '"':
		p.stringToken(n)
	case '{', '[':
		end := byte('}')
		if n.kind == '[' {
			end = ']'
		}
		p.at++
		p.space()
		for p.raw[p.at] != end {
			if n.kind == '{' {
				key := p.value(depth + 1)
				if key == nil {
					return nil
				}
				p.space()
				p.at++ // colon
				value := p.value(depth + 1)
				if value == nil {
					return nil
				}
				n.obj = append(n.obj, member{key, value})
			} else {
				value := p.value(depth + 1)
				if value == nil {
					return nil
				}
				n.arr = append(n.arr, value)
			}
			p.space()
			if p.raw[p.at] == ',' {
				p.at++
				p.space()
			}
		}
		p.at++
	default:
		for p.at < len(p.raw) && strings.IndexByte(" \r\n\t,}]", p.raw[p.at]) < 0 {
			p.at++
		}
		n.text = string(p.raw[start:p.at])
		if n.kind != 't' && n.kind != 'f' && n.text != "null" {
			n.kind = 'n'
		}
	}
	n.span = Span{start, p.at}
	return n
}

func (p *parser) stringToken(n *node) {
	start := p.at
	p.at++
	for p.raw[p.at] != '"' {
		if p.raw[p.at] != '\\' {
			p.at++
			continue
		}
		p.at++
		if p.raw[p.at] != 'u' {
			p.at++
			continue
		}
		code, _ := strconv.ParseUint(string(p.raw[p.at+1:p.at+5]), 16, 16)
		p.at += 5
		if code < 0xd800 || code > 0xdfff {
			continue
		}
		if code <= 0xdbff && p.at+6 <= len(p.raw) && p.raw[p.at] == '\\' && p.raw[p.at+1] == 'u' {
			low, _ := strconv.ParseUint(string(p.raw[p.at+2:p.at+6]), 16, 16)
			if low >= 0xdc00 && low <= 0xdfff {
				p.at += 6
				continue
			}
		}
		n.bad = true
	}
	p.at++
	raw := p.raw[start:p.at]
	n.bad = n.bad || !utf8.Valid(raw)
	if n.bad {
		p.bad = p.bad || p.strict
		return
	}
	_ = json.Unmarshal(raw, &n.text)
}

func (d *document) put(n *node, value string) {
	if n != nil && n.kind == '"' && !n.bad && n.text != value {
		b, _ := json.Marshal(value)
		d.replace(n, b)
	}
}

func (d *document) replace(n *node, raw []byte) {
	if d.edits == nil {
		d.edits = make(map[Span][]byte)
	}
	d.edits[n.span] = raw
}

func (d *document) encode() []byte {
	if len(d.edits) == 0 {
		return d.raw
	}
	spans := make([]Span, 0, len(d.edits))
	for s := range d.edits {
		spans = append(spans, s)
	}
	slices.SortFunc(spans, func(a, b Span) int { return a.Start - b.Start })
	var out bytes.Buffer
	last := 0
	for _, s := range spans {
		out.Write(d.raw[last:s.Start])
		out.Write(d.edits[s])
		last = s.End
	}
	out.Write(d.raw[last:])
	return out.Bytes()
}
