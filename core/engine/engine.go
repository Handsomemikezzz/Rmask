// Package engine masks and restores text deterministically. Detectors (package
// detect) only say where values are; this package decides what is masked,
// writes placeholders, and puts values back. It holds no state of its own:
// what a placeholder stands for comes from a Mappings implementation (the
// app's encrypted vault, or a future MCP server's store).
package engine

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"rmask/core/detect"
	"rmask/core/policy"
)

// MaxInput is the largest text Analyze accepts.
const MaxInput = 4 << 20

var (
	ErrTooLarge = errors.New("rmask: the text is larger than 4 MB")
	// ErrUnsafe means a self-check failed: the masked text still held a value
	// it should not, or did not restore to the input. Nothing is returned.
	ErrUnsafe = errors.New("rmask: masking failed its safety check; no output was produced")
)

// Mappings is where placeholders and their values are kept.
type Mappings interface {
	// PlaceholderFor returns the placeholder a value already has, if any.
	PlaceholderFor(value string) (string, bool)
	// ValueOf returns the value behind a canonical placeholder.
	ValueOf(placeholder string) (string, bool)
	// PlaceholderByID returns the canonical placeholder with this id, if any.
	PlaceholderByID(id string) (string, bool)
}

// Known is a value masked before. It is masked again wherever it appears,
// with the placeholder it already has.
type Known struct{ Value, Placeholder, Kind string }

// Options say what to mask beyond what the detectors find with High or
// Medium confidence.
type Options struct {
	Detectors []detect.Detector // nil: detect.Default()
	Ignore    []string          // values never masked (the user unticked them)
	Include   []string          // values always masked (selected by hand, or accepted suggestions)
	Known     []Known           // values masked before, from the vault

	// Policy is what the user decided about detection (package policy); nil
	// keeps the defaults. Per kind it turns findings off or into suggestions;
	// it adds the user's words and custom rules, which are always masked; and
	// its Allow values are never masked unless selected by hand (Include).
	// Heuristic=false leaves out the entropy heuristic when Detectors is nil.
	Policy *policy.Config

	// CompiledPolicy takes precedence over Policy when set.
	CompiledPolicy *policy.Compiled
	// ForceKnown remasks explicitly tracked values at word boundaries.
	ForceKnown []Known
	// AssignID supplies candidates for new mappings. Nil uses NewID.
	AssignID AssignFunc
}

// Item is one distinct value found in the text.
type Item struct {
	Value       string `json:"value"`
	Kind        string `json:"kind"`
	Placeholder string `json:"placeholder"` // "" when not selected
	Field       string `json:"field"`
	Rule        string `json:"rule"`
	Detector    string `json:"detector"` // rules, heuristic, manual, known
	Confidence  string `json:"confidence"`
	Selected    bool   `json:"selected"`
	New         bool   `json:"new"` // its placeholder was made by this analysis
	Count       int    `json:"count"`
	Hint        string `json:"hint"`
}

// Segment is a run of text; Item is the index of the value it shows, or -1.
type Segment struct {
	Text string `json:"text"`
	Item int    `json:"item"`
}

// Analysis is the result of masking a text.
type Analysis struct {
	Output   string    `json:"output"`
	Items    []Item    `json:"items"`
	Input    []Segment `json:"input"`  // the input, with every finding marked
	Masked   []Segment `json:"masked"` // the output, with every placeholder marked
	Existing []string  `json:"existing"`
	Warnings []string  `json:"warnings"`
}

// Selected are the items that are masked.
func (a *Analysis) Selected() []Item {
	var out []Item
	for _, it := range a.Items {
		if it.Selected {
			out = append(out, it)
		}
	}
	return out
}

type span struct {
	start, end  int
	f           detect.Finding
	selected    bool
	placeholder string // set for known values
	knownID     string // optional ID supplied by a KnownMatcher
	forced      bool
}

// Analyze masks text. It never returns an output that still holds a masked
// value or that would not restore to the input: on any failure it returns an
// error and no output.
func Analyze(text string, o Options, m Mappings) (*Analysis, error) {
	plan, err := buildPlan(text, PlanOptions{Options: o}, true)
	if err != nil {
		return nil, err
	}
	return renderAnalysis(plan, m, o.AssignID, true)
}

func buildPlan(text string, o PlanOptions, legacyErrors bool) (*MaskPlan, error) {
	if len(text) > MaxInput {
		return nil, ErrTooLarge
	}
	if !utf8.ValidString(text) {
		return nil, errors.New("rmask: the text is not valid UTF-8")
	}

	dets := o.Detectors
	if dets == nil {
		dets = detect.Default()
		if (o.CompiledPolicy != nil && !o.CompiledPolicy.Heuristic()) ||
			(o.CompiledPolicy == nil && o.Policy != nil && !o.Policy.Heuristic) {
			dets = []detect.Detector{detect.Rules{}}
		}
	}
	if o.KeyedContext != "" {
		dets = append(append([]detect.Detector(nil), dets...), keyedDetector(o.KeyedContext))
	}
	ignore := toSet(o.Ignore)
	include := toSet(o.Include)
	allows := func(string) bool { return false }
	actionFor := func(string) policy.Action { return policy.Mask }
	userIndex := -1
	if o.CompiledPolicy != nil {
		allows, actionFor = o.CompiledPolicy.Allows, o.CompiledPolicy.ActionFor
		dets = append(append([]detect.Detector(nil), dets...), userDetector{compiled: o.CompiledPolicy})
		userIndex = len(dets) - 1
	} else if o.Policy != nil {
		if err := o.Policy.Validate(); err != nil {
			return nil, ErrBadPolicy
		}
		allow := toSet(o.Policy.Allow)
		allows = func(v string) bool { return allow[v] }
		actionFor = o.Policy.ActionFor
		dets = append(append([]detect.Detector(nil), dets...), userDetector{cfg: o.Policy})
		userIndex = len(dets) - 1
	}
	plan := &MaskPlan{text: text, existing: FindPlaceholders(text), include: include, ignore: ignore, allows: allows}
	protected := plan.protected
	allowed := plan.Exempts

	// 1. what the detectors find
	var base []span
	for di, d := range dets {
		fs, err := d.Detect(text)
		if err != nil {
			if legacyErrors {
				return nil, fmt.Errorf("rmask: detector %s failed: %w", d.Name(), err)
			}
			return nil, errDetectorFailed
		}
		for _, f := range fs {
			if f.Start < 0 || f.End > len(text) || f.End <= f.Start || protected(f.Start, f.End) {
				continue
			}
			if detect.IsPlaceholderToken(text[f.Start:f.End]) {
				continue
			}
			if f.Detector == "" {
				f.Detector = d.Name()
			}
			v := text[f.Start:f.End]
			if allowed(v) {
				continue
			}
			sel := !ignore[v] && (f.Confidence >= detect.Medium || include[v])
			if di != userIndex {
				switch actionFor(f.Kind) {
				case policy.Off:
					continue // (a value picked by hand is added below)
				case policy.Suggest:
					sel = !ignore[v] && include[v]
				}
			}
			base = append(base, span{start: f.Start, end: f.End, f: f, selected: sel})
		}
	}

	// 2. values the user selected by hand
	for v := range include {
		if len(v) < 2 { // (allowed values are not skipped: picking one by hand wins)
			continue
		}
		for _, at := range occurrences(text, v, false) {
			if protected(at, at+len(v)) {
				continue
			}
			base = append(base, span{start: at, end: at + len(v), selected: true,
				f: detect.Finding{Start: at, End: at + len(v), Kind: detect.KindSecret, Rule: "manual", Confidence: detect.High, Detector: "manual"}})
		}
	}

	// 3. a value masked once is masked wherever else it appears in the text,
	// and so is a value masked before (the vault's)
	var extra []span
	repeated := map[string]bool{}
	for _, s := range base {
		v := text[s.start:s.end]
		if !s.selected || repeated[v] || !repeatable(v) {
			continue
		}
		repeated[v] = true
		for _, at := range occurrences(text, v, len(v) < 12) {
			if !protected(at, at+len(v)) {
				f := s.f
				f.Start, f.End, f.Detector, f.Rule = at, at+len(v), "repeat", "repeat"
				extra = append(extra, span{start: at, end: at + len(v), f: f, selected: true})
			}
		}
	}
	extra = append(extra, knownSpans(text, o.Known, func(v string) bool {
		return repeated[v] || ignore[v] || allowed(v) || !repeatable(v)
	}, protected)...)

	extra = append(extra, plan.forcedSpans(o.ForceKnown)...)
	matches, err := plan.blindSpans(o.KnownMatcher, repeated)
	if err != nil {
		return nil, err
	}
	candidates := append(append(base, extra...), matches...)
	if !legacyErrors {
		plan.candidates = candidates
	}
	plan.spans = resolveSpans(text, candidates)
	return plan, nil
}

// resolveSpans keeps one span per masked region and retains suggestions only
// where nothing is masked.
func resolveSpans(text string, candidates []span) []span {
	var sel, unsel []span
	for _, s := range candidates {
		if s.selected {
			sel = append(sel, s)
		} else {
			unsel = append(unsel, s)
		}
	}
	sel = merge(text, sel)
	unsel = merge(text, unsel)
	var spans []span
	spans = append(spans, sel...)
	for _, u := range unsel {
		if !overlapsAny(u, sel) {
			spans = append(spans, u)
		}
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	return spans
}

func renderAnalysis(plan *MaskPlan, m Mappings, assign AssignFunc, detailed bool) (*Analysis, error) {
	text, spans := plan.text, plan.spans
	res := &Analysis{}
	var unknownExisting int
	seen := map[string]bool{}
	for _, t := range plan.existing {
		if _, ok := m.ValueOf(t.Canonical); ok {
			if !seen[t.Canonical] {
				res.Existing = append(res.Existing, t.Canonical)
				seen[t.Canonical] = true
			}
		} else {
			unknownExisting++
		}
	}

	// 5. one item per distinct value
	index := map[string]int{}
	var knownIDs map[int]string
	for _, s := range spans {
		v := text[s.start:s.end]
		key := v
		if !s.selected {
			key = "\x00" + v // a suggestion is its own item until it is accepted
		}
		if s.knownID != "" {
			if knownIDs == nil {
				knownIDs = make(map[int]string)
			}
			i, ok := index[key]
			if !ok {
				i = len(res.Items)
			}
			if old := knownIDs[i]; old != "" && old != s.knownID {
				return nil, ErrUnsafe
			}
			knownIDs[i] = s.knownID
		}
		if i, ok := index[key]; ok {
			it := &res.Items[i]
			it.Count++
			better(it, s)
			continue
		}
		index[key] = len(res.Items)
		it := Item{Value: v, Kind: s.f.Kind, Field: s.f.Field, Rule: s.f.Rule, Detector: s.f.Detector,
			Confidence: s.f.Confidence.String(), Selected: s.selected, Count: 1, Placeholder: s.placeholder}
		if detailed {
			it.Hint = Hint(v)
		}
		res.Items = append(res.Items, it)
	}

	// 6. placeholders: the one a value already has, else a new one
	used := map[string]bool{}
	var usedIDs map[string]bool
	if assign != nil {
		usedIDs = make(map[string]bool)
	}
	var lowerText string
	for i := range res.Items {
		it := &res.Items[i]
		if !it.Selected {
			it.Placeholder = ""
			continue
		}
		if !ValidKind(it.Kind) {
			it.Kind = detect.KindSecret
		}
		if id := knownIDs[i]; id != "" {
			p, ok := m.PlaceholderByID(id)
			_, mappedID, issued := canonicalIssued(p)
			if !ok || !issued || mappedID != id || (it.Placeholder != "" && it.Placeholder != p) {
				return nil, ErrUnsafe
			}
			it.Placeholder = p
		}
		if p, ok := m.PlaceholderFor(it.Value); ok {
			if knownIDs[i] != "" && p != it.Placeholder {
				return nil, ErrUnsafe
			}
			it.Placeholder = p
		}
		if it.Placeholder == "" || used[it.Placeholder] {
			if lowerText == "" {
				lowerText = strings.ToLower(text)
			}
			p, err := newPlaceholder(it.Kind, it.Value, lowerText, m, used, usedIDs, assign)
			if err != nil {
				return nil, err
			}
			it.Placeholder, it.New = p, true
		}
		used[it.Placeholder] = true
		if usedIDs != nil {
			if i := strings.LastIndexByte(it.Placeholder, '_'); i >= 0 {
				usedIDs[it.Placeholder[i+1:]] = true
			}
		}
	}

	// 7. the output and the segments
	var out strings.Builder
	last := 0
	for _, s := range spans {
		v := text[s.start:s.end]
		key := v
		if !s.selected {
			key = "\x00" + v
		}
		i := index[key]
		if last < s.start {
			if detailed {
				res.Input = append(res.Input, Segment{text[last:s.start], -1})
				res.Masked = append(res.Masked, Segment{text[last:s.start], -1})
			}
			out.WriteString(text[last:s.start])
		}
		masked := v
		if s.selected {
			masked = res.Items[i].Placeholder
		}
		if detailed {
			res.Input = append(res.Input, Segment{v, i})
			res.Masked = append(res.Masked, Segment{masked, i})
		}
		out.WriteString(masked)
		last = s.end
	}
	if last < len(text) {
		if detailed {
			res.Input = append(res.Input, Segment{text[last:], -1})
			res.Masked = append(res.Masked, Segment{text[last:], -1})
		}
		out.WriteString(text[last:])
	}
	res.Output = out.String()

	// 8. self-checks: no masked value is left, and the output restores to the input
	if err := verify(text, res, m, plan.forced); err != nil {
		return nil, err
	}

	if detailed && len(res.Existing) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("The text already contains %d Rmask placeholder(s); they were kept as they are.", len(res.Existing)))
	}
	if detailed && unknownExisting > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d placeholder-like token(s) in the text are not in your vault and were kept as written.", unknownExisting))
	}
	return res, nil
}

// better updates it with what a later span of the same value knows.
func better(it *Item, s span) {
	if it.Field == "" && s.f.Field != "" {
		it.Field = s.f.Field
	}
	if c := s.f.Confidence.String(); rank(c) > rank(it.Confidence) {
		it.Confidence = c
	}
	if (it.Detector == "repeat" || it.Detector == "known") && s.f.Detector != "repeat" && s.f.Detector != "known" {
		it.Detector, it.Rule, it.Kind = s.f.Detector, s.f.Rule, s.f.Kind
	}
	if it.Placeholder == "" && s.placeholder != "" {
		it.Placeholder = s.placeholder
	}
}

func rank(c string) int {
	switch c {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	}
	return 0
}

// merge resolves overlapping spans: one inside another goes with the outer
// one; two that overlap in part become one span covering both, so no part of
// either value is left in the clear.
func merge(text string, in []span) []span {
	if len(in) == 0 {
		return nil
	}
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].start != in[j].start {
			return in[i].start < in[j].start
		}
		if in[i].end != in[j].end {
			return in[i].end > in[j].end
		}
		return priority(in[i]) > priority(in[j])
	})
	out := []span{in[0]}
	for _, s := range in[1:] {
		cur := &out[len(out)-1]
		if s.start >= cur.end {
			out = append(out, s)
			continue
		}
		if s.start == cur.start && s.end == cur.end {
			// the same value found twice: keep the better kind, learn its field
			if cur.f.Field == "" {
				cur.f.Field = s.f.Field
			}
			if cur.placeholder == "" {
				cur.placeholder = s.placeholder
			}
			if cur.knownID == "" {
				cur.knownID = s.knownID
			}
			cur.forced = cur.forced || s.forced
			continue
		}
		if s.end > cur.end {
			cur.end = s.end
			cur.f.End = s.end
			cur.f.Rule = "merged"
			cur.placeholder = "" // the merged value is a new one
			cur.knownID = ""
			cur.forced = false
		}
	}
	return out
}

// priority orders findings of the same span: a format rule names a value best
// (an API key in API_KEY=… is an API_KEY), then a field, then the rest.
func priority(s span) int {
	switch {
	case s.f.Detector == "custom":
		return 6 // the user's own rule names a value best
	case s.f.Detector == "rules" && s.f.Rule != "field" && s.f.Rule != "cjk-field":
		return 5
	case s.f.Detector == "rules":
		return 4
	case s.f.Detector == "propagated":
		return 4
	case s.f.Detector == "known":
		return 3
	case s.f.Detector == "repeat":
		return 2
	case s.f.Detector == "manual", s.f.Detector == "term":
		return 1
	}
	return 0
}

func overlapsAny(s span, in []span) bool {
	for _, o := range in {
		if s.start < o.end && s.end > o.start {
			return true
		}
	}
	return false
}

// repeatable says a value is distinctive enough to be masked wherever it
// appears, not only where a rule found it: a password like "hunter2pass" is,
// a word like "password" or "admin" is not (it would mask the word itself
// everywhere, field names included).
func repeatable(v string) bool {
	if len(v) < 6 {
		return false
	}
	var letter, digit, other bool
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			letter = true
		case r >= '0' && r <= '9':
			digit = true
		default:
			other = true
		}
	}
	return letter && digit || other && (letter || digit) || len(v) >= 16 && letter
}

// occurrences are where v is in s. With whole set, only where it is not part
// of a longer run of letters and digits.
func occurrences(s, v string, whole bool) []int {
	var out []int
	for i := 0; i+len(v) <= len(s); {
		j := strings.Index(s[i:], v)
		if j < 0 {
			break
		}
		at := i + j
		if !whole || wholeAt(s, at, v) {
			out = append(out, at)
		}
		i = at + 1
	}
	return out
}

// wholeAt: v at s[at:] does not continue a word on either side.
func wholeAt(s string, at int, v string) bool {
	return (at == 0 || !isAlnum(s[at-1]) || !isAlnum(v[0])) && (at+len(v) == len(s) || !isAlnum(s[at+len(v)]) || !isAlnum(v[len(v)-1]))
}

// knownKeyLen is the shortest known value masked again.
const knownKeyLen = 8

// knownSpans finds every occurrence of the vault's values in the text without
// searching for each value in turn, so a preview with 200000 values costs
// about what it costs with 200. Values are grouped by length; for each length
// a rolling hash moves over the text once, a small bit filter turns away
// almost every position, and only a matching hash is compared byte for byte.
// The cost follows the text's length times the number of distinct value
// lengths, whatever prefixes the values share (sk-proj-…, eyJhbGci…).
//
// Short values (under 12 bytes) must stand as whole words, as
// occurrences(…, true) has them. A value listed twice keeps its first
// placeholder; values skip says are left out.
func knownSpans(text string, known []Known, skip func(string) bool, protected func(a, b int) bool) []span {
	if len(text) < knownKeyLen || len(known) == 0 {
		return nil
	}
	type group struct {
		ids    map[uint64][]int // hash → known values
		filter []uint64         // bit set of hashes
		mask   uint64
	}
	groups := map[int]*group{}
	seen := map[string]bool{}
	for i, k := range known {
		n := len(k.Value)
		if n < knownKeyLen || n > len(text) || seen[k.Value] || skip(k.Value) {
			continue
		}
		seen[k.Value] = true
		g := groups[n]
		if g == nil {
			g = &group{ids: map[uint64][]int{}}
			groups[n] = g
		}
		h := rollHash(k.Value)
		g.ids[h] = append(g.ids[h], i)
	}
	lens := make([]int, 0, len(groups))
	for n, g := range groups {
		lens = append(lens, n)
		bits := uint64(1024)
		for bits < uint64(len(g.ids))*16 {
			bits <<= 1
		}
		g.filter, g.mask = make([]uint64, bits/64), bits-1
		for h := range g.ids {
			b := (h >> 20) & g.mask
			g.filter[b/64] |= 1 << (b % 64)
		}
	}
	sort.Ints(lens)

	var out []span
	for _, n := range lens {
		g := groups[n]
		pow := uint64(1) // rollBase^(n-1)
		for range n - 1 {
			pow *= rollBase
		}
		h := rollHash(text[:n])
		for at := 0; ; at++ {
			if b := (h >> 20) & g.mask; g.filter[b/64]&(1<<(b%64)) != 0 {
				for _, i := range g.ids[h] {
					k := known[i]
					if text[at:at+n] != k.Value || n < 12 && !wholeAt(text, at, k.Value) || protected(at, at+n) {
						continue
					}
					out = append(out, span{start: at, end: at + n, selected: true, placeholder: k.Placeholder,
						f: detect.Finding{Start: at, End: at + n, Kind: k.Kind, Rule: "known", Confidence: detect.High, Detector: "known"}})
				}
			}
			if at+n >= len(text) {
				break
			}
			h = (h-uint64(text[at])*pow)*rollBase + uint64(text[at+n])
		}
	}
	return out
}

const rollBase = 1099511628211 // the FNV prime; any odd constant would do

// rollHash is the polynomial hash knownSpans rolls over the text (mod 2^64).
func rollHash(v string) uint64 {
	var h uint64
	for i := 0; i < len(v); i++ {
		h = h*rollBase + uint64(v[i])
	}
	return h
}

// AssignFunc produces a candidate ID for a new value at the given attempt
// number. Candidate IDs are always checked by the engine.
type AssignFunc func(kind, value string, attempt int) (string, error)

var errAssignID = errors.New("rmask: placeholder id allocation failed")

func newPlaceholder(kind, value, lowerText string, m Mappings, used, usedIDs map[string]bool, assign AssignFunc) (string, error) {
	for attempt := range 64 {
		var id string
		var err error
		if assign == nil {
			id, err = NewID()
			if err != nil {
				return "", err
			}
		} else {
			id, err = assign(kind, value, attempt)
			if err != nil {
				return "", errAssignID
			}
			if CheckID(id) != nil || usedIDs[id] {
				continue
			}
		}
		p := Format(kind, id)
		if used[p] || strings.Contains(lowerText, id) {
			continue
		}
		if _, taken := m.PlaceholderByID(id); taken {
			continue
		}
		return p, nil
	}
	return "", errors.New("rmask: could not make a unique placeholder")
}

// verify is the fail-safe: the output must not hold any masked value that is
// distinctive enough to have been masked everywhere, and restoring the output
// must give back exactly what restoring the input gives (the input itself,
// unless it already held placeholders).
func verify(text string, res *Analysis, m Mappings, forced map[string]bool) error {
	mine := map[string]string{}
	var selected []string
	for _, it := range res.Items {
		if !it.Selected {
			continue
		}
		if it.New {
			// a reused placeholder must restore through the store as it is
			mine[it.Placeholder] = it.Value
		}
		selected = append(selected, it.Value)
	}
	return newRenderVerifier(selected, forced).Verify(text, res.Output, overlay{mine, m})
}

type overlay struct {
	mine map[string]string
	m    Mappings
}

func (o overlay) ValueOf(p string) (string, bool) {
	if v, ok := o.mine[p]; ok {
		return v, true
	}
	return o.m.ValueOf(p)
}

func (o overlay) PlaceholderByID(id string) (string, bool) {
	for p := range o.mine {
		if strings.HasSuffix(p, "_"+id) {
			return p, true
		}
	}
	return o.m.PlaceholderByID(id)
}

func (o overlay) PlaceholderFor(v string) (string, bool) { return o.m.PlaceholderFor(v) }

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		if x != "" {
			m[x] = true
		}
	}
	return m
}

// Hint is as much of a value as can be shown where the value itself may not:
// a key's readable prefix (sk-, ghp_, xoxb-) or its first character, and its
// length.
func Hint(v string) string {
	r := []rune(v)
	n := len(r)
	if n < 4 {
		return fmt.Sprintf("•••• (%d)", n)
	}
	k := 1
	if n >= 16 {
		for i, c := range r[:8] {
			if c == '-' || c == '_' {
				k = i + 1
				break
			}
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				break
			}
		}
	}
	return fmt.Sprintf("%s•••• (%d)", string(r[:k]), n)
}
