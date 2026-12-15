package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"rmask/core/detect"
	"rmask/core/engine"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/protocol"
	"rmask/gateway/internal/store"
)

const (
	// maxValues bounds the distinct masked values in one request, including
	// values reused from history; only maxNew of them may be new mappings.
	maxValues      = store.MaxReused
	maxNew         = store.MaxNew
	maxLookups     = 512 // per-response store lookups for placeholders outside the request
	storePage      = 1024
	commitAttempts = 8
	idAttempts     = 128
	maxNodes       = 65536
	// maxScanBytes bounds each cross-node pass (propagation and residual
	// verification), whose cost is the number of values times the text size.
	maxScanBytes = 1 << 30
)

var errSensitiveStructure = errors.New("proxy: sensitive immutable JSON node")

type overlay struct {
	value       map[string]string
	id          map[string]string
	placeholder map[string]string
}

func newOverlay() *overlay {
	return &overlay{value: make(map[string]string), id: make(map[string]string), placeholder: make(map[string]string)}
}

func (o *overlay) PlaceholderFor(v string) (string, bool)   { p, ok := o.value[v]; return p, ok }
func (o *overlay) ValueOf(p string) (string, bool)          { v, ok := o.placeholder[p]; return v, ok }
func (o *overlay) PlaceholderByID(id string) (string, bool) { p, ok := o.id[id]; return p, ok }

func (o *overlay) insert(id, placeholder, value string) bool {
	if p, ok := o.id[id]; ok && p != placeholder {
		return false
	}
	if p, ok := o.value[value]; ok && p != placeholder {
		return false
	}
	if v, ok := o.placeholder[placeholder]; ok && v != value {
		return false
	}
	o.id[id], o.value[value], o.placeholder[placeholder] = placeholder, placeholder, value
	return true
}

type candidate struct {
	kind       string
	confidence detect.Confidence
	rule       string
	detector   string
}

func candidateRank(c candidate) int {
	switch {
	case c.detector == "custom":
		return 6
	case c.detector == "rules" && c.rule != "field" && c.rule != "cjk-field":
		return 5
	case c.detector == "rules" || c.detector == "propagated":
		return 4
	case c.detector == "known":
		return 3
	case c.detector == "repeat":
		return 2
	default:
		return 1
	}
}

func collect(dst map[string]candidate, span engine.PlannedSpan) {
	c := candidate{span.Kind, span.Confidence, span.Rule, span.Detector}
	old, ok := dst[span.Value]
	if !ok || c.confidence > old.confidence || c.confidence == old.confidence &&
		(candidateRank(c) > candidateRank(old) ||
			candidateRank(c) == candidateRank(old) && c.kind < old.kind) {
		dst[span.Value] = c
	}
}

func sortedKeys[V any](m map[string]V) []string {
	list := make([]string, 0, len(m))
	for key := range m {
		list = append(list, key)
	}
	slices.Sort(list)
	return list
}

type requestPlan struct {
	plans  []*engine.MaskPlan
	values map[string]candidate
	seeds  map[string]candidate
	forced map[string]bool
	ids    map[string]bool
}

func buildPlans(r *protocol.Request, t config.Tenant, matcher engine.KnownMatcher) (*requestPlan, error) {
	p := &requestPlan{plans: make([]*engine.MaskPlan, len(r.Nodes)), values: make(map[string]candidate),
		forced: make(map[string]bool), ids: make(map[string]bool), seeds: make(map[string]candidate)}
	for i, n := range r.Nodes {
		plan, err := engine.Plan(n.Value, engine.PlanOptions{
			Options: engine.Options{CompiledPolicy: t.Policy}, KeyedContext: n.KeyName, KnownMatcher: matcher})
		if err != nil {
			return nil, err
		}
		p.plans[i] = plan
		for _, s := range plan.Spans() {
			if s.Selected {
				if !n.Writable {
					return nil, errSensitiveStructure
				}
				if s.KnownID == "" && !s.Forced {
					collect(p.seeds, s)
				}
			}
		}
		if len(p.seeds) > maxValues {
			return nil, errLarge
		}
	}
	total := 0
	for _, n := range r.Nodes {
		total += len(n.Value)
	}
	repeated := make([]engine.Known, 0, len(p.seeds))
	for _, v := range sortedKeys(p.seeds) {
		if engine.HasLeakedValue(v, v, false) {
			repeated = append(repeated, engine.Known{Value: v, Kind: p.seeds[v].kind})
		}
	}
	if int64(len(repeated))*int64(total) > maxScanBytes {
		return nil, errLarge
	}
	for i, plan := range p.plans {
		plan = plan.WithPropagation(repeated)
		p.plans[i] = plan
		for _, s := range plan.Spans() {
			if !s.Selected {
				continue
			}
			if !r.Nodes[i].Writable {
				return nil, errSensitiveStructure
			}
			collect(p.values, s)
			if s.KnownID != "" {
				p.ids[s.KnownID] = true
			}
			if s.Forced {
				p.forced[s.Value] = true
			}
		}
		for _, tok := range plan.Existing() {
			if engine.CheckID(tok.ID) == nil {
				p.ids[tok.ID] = true
			}
		}
		if len(p.values) > maxValues || len(p.ids) > maxValues {
			return nil, errLarge
		}
	}
	selected := len(p.values) + len(p.seeds) + len(p.forced)
	if int64(selected)*int64(total) > maxScanBytes {
		return nil, errLarge
	}
	return p, nil
}

func valueIndex(key keys.Key, value string) string {
	index := keys.BlindIndex(key, value)
	return hex.EncodeToString(index[:])
}

func decrypt(ring *keys.TenantKeys, scope store.Scope, key keys.Key, r store.Record) (string, error) {
	kind, value, err := ring.Decrypt(scope.ID, r.Placeholder(), r.Encrypted)
	if err != nil || kind != r.Kind || valueIndex(key, value) != r.BlindIndex {
		return "", store.ErrUnavailable
	}
	return value, nil
}

// stage builds all mappings before rendering. ID candidates rejected by the
// last commit (including tombstones invisible to Get) are skipped on retry.
// rows holds every mapping the request uses (loaded or new), so the response
// can restore them without copies from the commit result.
//
// extra are ids the sent-text memo refers to (sent.go). They are loaded into
// the overlay and memoRows only, when they fit within MaxReused; a missing,
// unreadable or conflicting one is left out, and the nodes that refer to it
// are masked as new text. None is committed unless a replay uses it (adopt).
func (h *Handler) stage(ctx context.Context, scope store.Scope, ring *keys.TenantKeys, p *requestPlan,
	input string, skip map[string]bool, extra []string) (*overlay, store.CommitRequest, map[string]store.Record,
	map[string]store.Record, error) {
	r := store.CommitRequest{LeaseTTL: h.leaseTTL}
	rows := make(map[string]store.Record)
	memoRows := make(map[string]store.Record)
	view := newOverlay()
	order := sortedKeys(p.values)
	indexKey := ring.ScopeIndexHMACKey(scope.ID)
	indices := make([]string, len(order))
	for i, v := range order {
		indices[i] = valueIndex(indexKey, v)
	}
	ids := make(map[string]bool, len(p.ids))
	for id := range p.ids {
		ids[id] = true
	}
	for start := 0; start < len(indices); start += storePage {
		cold, err := h.db.GetByValueIndex(ctx, scope, indices[start:min(len(indices), start+storePage)])
		if err != nil {
			return nil, r, nil, nil, err
		}
		for _, id := range cold {
			ids[id] = true
		}
	}
	wanted := sortedKeys(ids)
	for start := 0; start < len(wanted); start += storePage {
		loaded, err := h.db.Get(ctx, scope, wanted[start:min(len(wanted), start+storePage)])
		if err != nil {
			return nil, r, nil, nil, err
		}
		for _, id := range sortedKeys(loaded) {
			row := loaded[id]
			v, err := decrypt(ring, scope, indexKey, row)
			if err != nil || !view.insert(id, row.Placeholder(), v) {
				return nil, r, nil, nil, store.ErrUnavailable
			}
			rows[id] = row
			r.Reused = append(r.Reused, id)
		}
	}
	if len(r.Reused) > store.MaxReused {
		return nil, r, nil, nil, errLarge
	}
	var memo []string
	for _, id := range extra {
		if _, ok := rows[id]; !ok {
			memo = append(memo, id)
		}
	}
	if len(r.Reused)+len(memo) <= store.MaxReused {
		for start := 0; start < len(memo); start += storePage {
			loaded, err := h.db.Get(ctx, scope, memo[start:min(len(memo), start+storePage)])
			if err != nil {
				break // the memo is optional: its nodes are masked as new text
			}
			for _, id := range sortedKeys(loaded) {
				row := loaded[id]
				ids[id] = true // taken in this scope either way: never derived for a new value
				v, err := decrypt(ring, scope, indexKey, row)
				if err != nil || !view.insert(id, row.Placeholder(), v) {
					continue
				}
				memoRows[id] = row
			}
		}
	}
	for _, plan := range p.plans {
		for _, span := range plan.Spans() {
			if span.Selected && span.KnownID != "" {
				if id, ok := view.PlaceholderByID(span.KnownID); !ok || view.value[span.Value] != id {
					return nil, r, nil, nil, store.ErrMissing
				}
			}
		}
	}
	idKey := ring.ScopeIDHMACKey(scope.ID)
	for i, v := range order {
		if _, exists := view.PlaceholderFor(v); exists {
			continue
		}
		if len(r.New) >= maxNew {
			return nil, r, nil, nil, errLarge
		}
		if limit := h.config.Store.MaxValueBytes; limit > 0 && len(v) > limit {
			return nil, r, nil, nil, errLarge
		}
		kind := p.values[v].kind
		if !engine.ValidKind(kind) {
			kind = detect.KindSecret
		}
		var pick string
		for step := range idAttempts {
			id, err := keys.DeriveID(idKey, kind, v, uint32(step))
			if err != nil && !errors.Is(err, keys.ErrInvalidID) {
				return nil, r, nil, nil, store.ErrUnavailable
			}
			if err != nil || skip[id] || ids[id] || view.id[id] != "" || strings.Contains(input, id) {
				continue
			}
			pick = id
			break
		}
		if pick == "" {
			return nil, r, nil, nil, store.ErrConflict
		}
		placeholder := engine.Format(kind, pick)
		ciphertext, err := ring.Encrypt(scope.ID, placeholder, kind, v)
		if err != nil || !view.insert(pick, placeholder, v) {
			return nil, r, nil, nil, store.ErrUnavailable
		}
		rec := store.Record{ID: pick, Kind: kind, BlindIndex: indices[i], Encrypted: ciphertext}
		rows[pick] = rec
		r.New = append(r.New, rec)
	}
	return view, r, rows, memoRows, nil
}

// render masks every node. A node the sent-text memo remembers, and whose
// record still holds, is sent as it was sent before (sent.go); every other
// node is rendered from its plan and remembered for next time.
func render(a protocol.Adapter, r *protocol.Request, p *requestPlan, o *overlay, limit int, memo *sentState) ([]byte, error) {
	remaining := limit
	memo.begin(len(r.Nodes))
	for i, plan := range p.plans {
		input := r.Nodes[i].Value
		if out, ok := memo.replay(i, input, o); ok {
			remaining -= max(0, len(out)-len(input))
			if remaining < 0 || len(out) > limit {
				return nil, errLarge
			}
			memo.replayed[i] = true
			r.Nodes[i].Value = out
			continue
		} else if memo != nil && memo.found[i] != nil {
			memo.fellBack++
		}
		projected := len(input)
		for _, span := range plan.Spans() {
			if span.Selected {
				placeholder, ok := o.PlaceholderFor(span.Value)
				if !ok {
					return nil, engine.ErrUnsafe
				}
				projected += len(placeholder) - len(span.Value)
			}
		}
		remaining -= max(0, projected-len(input))
		if remaining < 0 || projected > limit {
			return nil, errLarge
		}
		res, err := engine.Render(plan, o, nil)
		if err != nil || len(res.New) != 0 || len(res.Output) != projected {
			return nil, engine.ErrUnsafe
		}
		for _, value := range res.Check.ForceKnown {
			p.forced[value] = true
		}
		memo.remember(i, input, res.Output, plan, o)
		r.Nodes[i].Value = res.Output
	}
	body, err := a.EncodeRequest(r)
	if err != nil {
		return nil, engine.ErrUnsafe
	}
	if len(body) > limit {
		return nil, errLarge
	}
	return body, nil
}

// verify re-decodes the body and checks every node. A replayed node gets the
// restore round trip and must equal its recorded output; the residual checks
// (selected and ForceKnown values) are waived only there, because its whole
// text went to this upstream in exactly this form before. Every other node,
// including any new text, is checked against all selected values as usual.
func verify(a protocol.Adapter, r *protocol.Request, p *requestPlan, o *overlay, original []string, body []byte,
	memo *sentState) error {
	decoded, err := a.DecodeRequest(body)
	if err != nil || len(decoded.Unknown) != 0 || len(decoded.Nodes) != len(r.Nodes) || !r.VerifyPseudonym(decoded) ||
		!slices.Equal(decoded.Refs, r.Refs) || !slices.Equal(decoded.Media, r.Media) {
		return engine.ErrUnsafe
	}
	selected := sortedKeys(p.values)
	for value := range p.seeds {
		if _, ok := p.values[value]; !ok {
			selected = append(selected, value)
		}
	}
	check := engine.VerifyOptions{Selected: selected, ForceKnown: sortedKeys(p.forced)}
	for i, n := range decoded.Nodes {
		expected := r.Nodes[i]
		nodeCheck := check
		if memo != nil && memo.replayed[i] {
			if !expected.Writable || !memo.matches(i, n.Value) {
				return engine.ErrUnsafe
			}
			nodeCheck = engine.VerifyOptions{}
		}
		if n.Value != expected.Value || n.Path != expected.Path || n.KeyName != expected.KeyName ||
			n.JSONType != expected.JSONType || n.Writable != expected.Writable || n.ScanOnly != expected.ScanOnly ||
			engine.VerifyRendered(original[i], n.Value, o, nodeCheck) != nil {
			return engine.ErrUnsafe
		}
	}
	return nil
}

type maskResult struct {
	headers http.Header // validated client protocol controls (controlHeaders)
	body    []byte
	commit  store.CommitResult
	rows    map[string]store.Record
	hits    map[string]int
	// sentReplayed counts nodes sent again as remembered; sentFallback counts
	// remembered nodes whose record no longer held and were masked as new.
	sentReplayed, sentFallback int
	// sent is written to the memo once the upstream answers 2xx.
	sent *sentState
}

func (h *Handler) mask(ctx context.Context, t config.Tenant, scope store.Scope, target *sentTarget, a protocol.Adapter,
	r *protocol.Request) (maskResult, error) {
	var none maskResult
	if len(r.Nodes) > maxNodes {
		return none, errLarge
	}
	original := make([]string, len(r.Nodes))
	var input strings.Builder
	for i, n := range r.Nodes {
		if len(n.Value) > t.Limits.NodeBytes {
			return none, errLarge
		}
		original[i] = n.Value
		input.WriteString(strings.ToLower(n.Value))
		input.WriteByte(0)
	}
	var idem [32]byte
	if _, err := rand.Read(idem[:]); err != nil {
		return none, store.ErrUnavailable
	}
	skip := make(map[string]bool)
	memo := h.sentLookup(ctx, t.Keys, scope, target, r)
	for range commitAttempts {
		for i, v := range original {
			r.Nodes[i].Value = v
		}
		matcher, meta, err := h.known.Load(ctx, scope, t.Keys, t.RemaskRestoredShortValues)
		if errors.Is(err, store.ErrEpoch) {
			continue
		}
		if err != nil {
			return none, store.ErrUnavailable
		}
		p, err := buildPlans(r, t, matcher)
		if err != nil {
			return none, err
		}
		view, req, rows, memoRows, err := h.stage(ctx, scope, t.Keys, p, input.String(), skip, memo.memoIDs())
		if errors.Is(err, store.ErrMissing) || errors.Is(err, store.ErrEpoch) {
			continue
		}
		if err != nil {
			return none, err
		}
		req.Epoch, req.IdemKey = meta.Epoch, idem[:]
		// No upstream I/O until both commit confirmation and semantic
		// verification succeed. Render before commit to avoid storing a
		// request that exceeds its output budget.
		body, err := render(a, r, p, view, t.Limits.OutputBytes, memo)
		if err != nil {
			return none, err
		}
		memoUsed, err := memo.adopt(&req, rows, memoRows)
		if err != nil {
			return none, err
		}
		result := store.CommitResult{Meta: meta}
		leaseStarted := time.Now()
		if len(req.New) != 0 || len(req.Reused) != 0 {
			// A request that uses no mapping writes nothing: no lease, no
			// idempotency record and no change-log entry.
			result, err = h.commit(ctx, scope, req)
			if memoUsed > 0 && err != nil && !errors.Is(err, store.ErrUnavailable) {
				// The memo is optional and its ids may be why the commit
				// failed (gone, rebound, pinning a full scope): retry
				// without it, masking those nodes as new text.
				memo.disabled = true
				for _, id := range result.ConflictingIDs {
					skip[id] = true
				}
				continue
			}
			if errors.Is(err, store.ErrConflict) {
				for _, id := range result.ConflictingIDs {
					skip[id] = true
				}
				continue
			}
			if errors.Is(err, store.ErrEpoch) || errors.Is(err, store.ErrMissing) || errors.Is(err, errUncommitted) {
				continue
			}
			if err != nil {
				return none, err
			}
			if !confirmed(result, req, rows) {
				if memoUsed == 0 {
					return maskResult{commit: result}, store.ErrUnavailable
				}
				// A memo id may have been rebound between Get and Commit.
				// Drop this commit's lease and retry without the memo under
				// a new idempotency key (the old key answers with this
				// result).
				h.release(scope, result.LeaseID)
				if _, err := rand.Read(idem[:]); err != nil {
					return none, store.ErrUnavailable
				}
				memo.disabled = true
				continue
			}
		}
		if err := verify(a, r, p, view, original, body, memo); err != nil {
			return maskResult{commit: result}, err
		}
		hits := make(map[string]int)
		count := func(placeholder string) {
			hits[placeholder[len(engine.Prefix):strings.LastIndexByte(placeholder, '_')]]++
		}
		replayed := 0
		for i, plan := range p.plans {
			if memo != nil && memo.replayed[i] {
				replayed++
				for _, place := range memo.found[i].places {
					placeholder, _ := view.PlaceholderByID(place.id)
					count(placeholder)
				}
				continue
			}
			for _, span := range plan.Spans() {
				if span.Selected {
					placeholder, _ := view.PlaceholderFor(span.Value)
					count(placeholder)
				}
			}
		}
		// A result recovered through CheckCommit can outlive its lease.
		// Renew before forwarding when confirmation or verification has
		// used a meaningful part of the original lease window.
		if result.LeaseID != "" && time.Since(leaseStarted) >= h.leaseTTL/2 {
			renew, cancel := context.WithTimeout(ctx, min(h.storeTimeout, h.leaseTTL/3))
			err := h.db.RenewLease(renew, scope, result.LeaseID, h.leaseTTL)
			cancel()
			if err != nil {
				return maskResult{commit: result}, store.ErrUnavailable
			}
		}
		out := maskResult{body: body, commit: result, rows: rows, hits: hits, sentReplayed: replayed, sent: memo}
		if memo != nil {
			out.sentFallback = memo.fellBack
		}
		return out, nil
	}
	return none, store.ErrConflict
}

var errUncommitted = errors.New("proxy: commit absent")

func (h *Handler) commit(ctx context.Context, scope store.Scope, req store.CommitRequest) (store.CommitResult, error) {
	attempt, cancel := context.WithTimeout(ctx, h.storeTimeout)
	result, err := h.db.Commit(attempt, scope, req)
	cancel()
	switch {
	case err == nil, errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrMissing), errors.Is(err, store.ErrEpoch),
		errors.Is(err, store.ErrCapacity), errors.Is(err, store.ErrInvalid):
		return result, err
	}
	check, stop := context.WithTimeout(ctx, h.storeTimeout)
	defer stop()
	result, ok, err := h.db.CheckCommit(check, scope, req.IdemKey)
	if err != nil {
		return store.CommitResult{}, store.ErrUnavailable
	}
	if !ok {
		return store.CommitResult{}, errUncommitted
	}
	return result, nil
}

// confirmed checks that the store committed exactly the mappings this request
// rendered with: same epoch, same (id, kind, blind index) set. The blind
// index binds each id to its logical value without the store echoing records.
func confirmed(result store.CommitResult, req store.CommitRequest, rows map[string]store.Record) bool {
	if result.LeaseID == "" || result.Meta.Epoch == 0 || req.Epoch != 0 && result.Meta.Epoch != req.Epoch ||
		result.Count != len(rows) || len(rows) != len(req.Reused)+len(req.New) {
		return false
	}
	set := make([]store.Mapped, 0, len(rows))
	for id, row := range rows {
		set = append(set, store.Mapped{ID: id, Kind: row.Kind, BlindIndex: row.BlindIndex})
	}
	return result.Digest == store.MappingDigest(set)
}
