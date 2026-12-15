package proxy

import (
	"context"
	"crypto/hmac"
	"encoding/binary"
	"net"
	"net/url"
	"strings"
	"time"

	"rmask/core/engine"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/protocol"
	"rmask/gateway/internal/store"
)

// Sent-text memo (gateway-plan §8.2). A text node that went upstream before,
// in the same scope and on the same route, is sent again exactly as it went:
// masked where it was masked, and as written where it went as written, even
// if a value in it is known now. Masking it now keeps nothing from that
// upstream, which already has it, and changing it would change the prompt
// prefix from that message on. Texts not remembered, or whose record no
// longer holds, are masked as usual. The idea follows Magpie's sent memo
// (internal/redact/known.go; MIT); the code is the gateway's own.
//
// Where: entries live in one container per tenant + principal (sentTarget),
// so a client choosing new sessions cannot grow the memo past the
// principal's bound; the record name is keyed by the session-narrowed scope,
// so sessions still never share records. The route in the record name is the
// upstream's identity (route id, normalized target URL and credential
// variable name), so changing where a route points invalidates its records.
//
// When: entries are written only after the upstream answered 2xx, in the
// background (sentSaveAsync); a text the upstream never received is never
// remembered as sent.
//
// An entry holds a keyed digest of the masked output and, for each masked
// place, its byte offsets in the logical value and the placeholder id; never
// a value. A replay is used only if every id still maps, in this scope, to
// exactly the bytes at its place (the blind index binding, checked through
// the request overlay after decrypting the record) and the rebuilt output has
// the recorded digest. Otherwise the node is masked as new text.

const (
	sentVersion   = 1
	sentHeader    = 1 + 16
	sentPlaceSize = 4 + 4 + engine.IDLength
)

type sentPlace struct {
	start, end int
	id         string
}

type sentRecord struct {
	digest [16]byte
	places []sentPlace
}

func (r sentRecord) encode() ([]byte, bool) {
	size := sentHeader + sentPlaceSize*len(r.places)
	if size > store.MaxSentValue {
		return nil, false
	}
	out := make([]byte, 0, size)
	out = append(out, sentVersion)
	out = append(out, r.digest[:]...)
	for _, p := range r.places {
		if p.start < 0 || p.end <= p.start || uint64(p.end) > 1<<32-1 || len(p.id) != engine.IDLength {
			return nil, false
		}
		out = binary.BigEndian.AppendUint32(out, uint32(p.start))
		out = binary.BigEndian.AppendUint32(out, uint32(p.end))
		out = append(out, p.id...)
	}
	return out, true
}

func decodeSent(raw []byte) (*sentRecord, bool) {
	if len(raw) < sentHeader || raw[0] != sentVersion || (len(raw)-sentHeader)%sentPlaceSize != 0 {
		return nil, false
	}
	r := &sentRecord{digest: [16]byte(raw[1:sentHeader])}
	last := 0
	for at := sentHeader; at < len(raw); at += sentPlaceSize {
		p := sentPlace{start: int(binary.BigEndian.Uint32(raw[at:])), end: int(binary.BigEndian.Uint32(raw[at+4:])),
			id: string(raw[at+8 : at+sentPlaceSize])}
		if p.start < last || p.end <= p.start || engine.CheckID(p.id) != nil {
			return nil, false
		}
		last = p.end
		r.places = append(r.places, p)
	}
	return r, true
}

// sentTarget is where a request's memo lives and which upstream it is for.
type sentTarget struct {
	container store.Scope // tenant + principal, never narrowed by session
	route     string      // routeIdentity of the upstream
}

// routeIdentity names an upstream for the memo: its route id, its target
// (scheme, host, port and path as forward builds them) and the name of the
// credential variable (the account), never the credential itself.
func routeIdentity(u *url.URL, up config.Upstream) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	target := scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port) + strings.TrimRight(u.EscapedPath(), "/")
	return string(keys.EncodeLengthPrefixed(up.ID, target, up.CredentialEnv))
}

// sentState is one request's view of the memo. Keys and found are per node.
type sentState struct {
	db        store.SentStore
	container store.Scope
	// disabled stops replays for the rest of the request after a commit
	// failed while it used memo ids: the memo never fails a request.
	disabled bool
	key      keys.Key
	keys     []string
	found    []*sentRecord
	raw      map[string][]byte // entries found only in the old generation
	ids      []string          // ids the found records reference
	// Per render attempt:
	replayed []bool
	fresh    map[string][]byte
	fellBack int
}

func (h *Handler) sentStore() store.SentStore {
	if h.config.Store.Sent.Disabled {
		return nil
	}
	return h.sent
}

// sentLookup reads the memo for every writable node. Any failure reads as
// "nothing remembered": the request is masked as usual.
func (h *Handler) sentLookup(ctx context.Context, ring *keys.TenantKeys, scope store.Scope, target *sentTarget,
	r *protocol.Request) *sentState {
	db := h.sentStore()
	if db == nil || target == nil {
		return nil
	}
	route := target.route
	s := &sentState{db: db, container: target.container, key: ring.ScopeSentHMACKey(scope.ID), keys: make([]string, len(r.Nodes)),
		found: make([]*sentRecord, len(r.Nodes)), raw: make(map[string][]byte)}
	unique := make(map[string]bool)
	var order []string
	for i, n := range r.Nodes {
		if !n.Writable || n.Value == "" {
			continue
		}
		k := keys.SentTextKey(s.key, route, n.KeyName, n.Value)
		s.keys[i] = k
		if !unique[k] {
			unique[k] = true
			order = append(order, k)
		}
	}
	got := make(map[string]store.SentEntry)
	for start := 0; start < len(order); start += store.MaxSentBatch {
		read, cancel := context.WithTimeout(ctx, h.storeTimeout)
		page, err := db.GetSent(read, s.container, order[start:min(len(order), start+store.MaxSentBatch)])
		cancel()
		if err != nil {
			return s
		}
		for k, e := range page {
			got[k] = e
		}
	}
	records := make(map[string]*sentRecord, len(got))
	ids := make(map[string]bool)
	for k, e := range got {
		rec, ok := decodeSent(e.Value)
		if !ok {
			continue
		}
		records[k] = rec
		if e.Old {
			s.raw[k] = e.Value
		}
		for _, p := range rec.places {
			ids[p.id] = true
		}
	}
	for i, k := range s.keys {
		rec := records[k]
		if k == "" || rec == nil {
			continue
		}
		if n := len(rec.places); n > 0 && rec.places[n-1].end > len(r.Nodes[i].Value) {
			continue
		}
		s.found[i] = rec
	}
	s.ids = sortedKeys(ids)
	return s
}

// replay rebuilds a remembered output. It fails unless every id is bound to
// the exact bytes at its place and the output is the one recorded.
func (s *sentState) replay(i int, value string, o *overlay) (string, bool) {
	if s == nil || s.disabled || s.found[i] == nil {
		return "", false
	}
	rec := s.found[i]
	var b strings.Builder
	last := 0
	for _, p := range rec.places {
		if p.start < last || p.end > len(value) {
			return "", false
		}
		placeholder, ok := o.PlaceholderByID(p.id)
		if !ok {
			return "", false
		}
		if v, ok := o.ValueOf(placeholder); !ok || v != value[p.start:p.end] {
			return "", false
		}
		b.WriteString(value[last:p.start])
		b.WriteString(placeholder)
		last = p.end
	}
	b.WriteString(value[last:])
	out := b.String()
	if !s.matches(i, out) || engine.VerifyRendered(value, out, o, engine.VerifyOptions{}) != nil {
		return "", false
	}
	return out, true
}

func (s *sentState) matches(i int, output string) bool {
	d := keys.SentOutputDigest(s.key, output)
	return hmac.Equal(d[:], s.found[i].digest[:])
}

// begin resets per-attempt state before rendering.
func (s *sentState) begin(nodes int) {
	if s == nil {
		return
	}
	s.replayed = make([]bool, nodes)
	s.fresh = make(map[string][]byte)
	s.fellBack = 0
}

// remember records how a node rendered as new text was masked. The record is
// kept only if rebuilding the output from its places gives the same output.
func (s *sentState) remember(i int, input, output string, plan *engine.MaskPlan, o *overlay) {
	if s == nil || s.keys[i] == "" {
		return
	}
	rec := sentRecord{digest: keys.SentOutputDigest(s.key, output)}
	var b strings.Builder
	last := 0
	for _, span := range plan.Spans() {
		if !span.Selected {
			continue
		}
		placeholder, ok := o.PlaceholderFor(span.Value)
		if !ok || span.Start < last || input[span.Start:span.End] != span.Value {
			return
		}
		rec.places = append(rec.places, sentPlace{span.Start, span.End, placeholder[len(placeholder)-engine.IDLength:]})
		b.WriteString(input[last:span.Start])
		b.WriteString(placeholder)
		last = span.End
	}
	b.WriteString(input[last:])
	if b.String() != output {
		return
	}
	if raw, ok := rec.encode(); ok {
		s.fresh[s.keys[i]] = raw
	}
}

// memoIDs are the ids the memo may need loaded; none once it is disabled.
func (s *sentState) memoIDs() []string {
	if s == nil || s.disabled {
		return nil
	}
	return s.ids
}

// adopt adds to the commit the ids that replayed nodes use and the request
// has not loaded for other reasons, and returns how many it added. Ids loaded
// for the memo but not used are never committed.
func (s *sentState) adopt(req *store.CommitRequest, rows, memoRows map[string]store.Record) (int, error) {
	if s == nil {
		return 0, nil
	}
	added := 0
	for i, replayed := range s.replayed {
		if !replayed {
			continue
		}
		for _, p := range s.found[i].places {
			if _, ok := rows[p.id]; ok {
				continue
			}
			row, ok := memoRows[p.id]
			if !ok {
				return 0, engine.ErrUnsafe
			}
			rows[p.id] = row
			req.Reused = append(req.Reused, p.id)
			added++
		}
	}
	return added, nil
}

// sentWriteTimeout bounds one request's memo write in total.
const sentWriteTimeout = 2 * time.Second

// sentSaveAsync remembers the texts masked as new and rewrites the
// old-generation entries that were replayed, refreshing the memo's TTL. It is
// called only once the upstream has answered 2xx, so every text remembered
// was received by that upstream; it runs in the background under one short
// timeout and never delays the response. A failure, or a full write queue,
// only means the next request masks those texts again.
func (h *Handler) sentSaveAsync(s *sentState) {
	if s == nil || s.replayed == nil {
		return
	}
	entries := make(map[string][]byte, len(s.fresh))
	for i, k := range s.keys {
		if s.replayed[i] {
			if raw, ok := s.raw[k]; ok {
				entries[k] = raw
			}
		}
	}
	for k, raw := range s.fresh {
		if _, replayed := entries[k]; !replayed {
			entries[k] = raw
		}
	}
	select {
	case h.sentWrites <- struct{}{}:
	default:
		return
	}
	h.sentWG.Add(1)
	go func() {
		defer func() { <-h.sentWrites; h.sentWG.Done(); _ = recover() }()
		ctx, cancel := context.WithTimeout(context.Background(), min(h.storeTimeout, sentWriteTimeout))
		defer cancel()
		order := sortedKeys(entries)
		for start := 0; start == 0 || start < len(order); start += store.MaxSentBatch {
			page := make(map[string][]byte)
			for _, k := range order[start:min(len(order), start+store.MaxSentBatch)] {
				page[k] = entries[k]
			}
			if s.db.PutSent(ctx, s.container, page) != nil {
				return
			}
		}
	}()
}
