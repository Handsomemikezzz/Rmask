package engine

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"rmask/core/detect"
)

var (
	errDetectorFailed = errors.New("rmask: detector failed")
	errKnownMatch     = errors.New("rmask: known value matching failed")
)

// KnownMatcher identifies previously mapped substrings without exposing a
// plaintext dictionary. Implementations must confirm matches, for example
// by comparing a keyed digest of each candidate window.
type KnownMatcher interface {
	Match(text string) ([]KnownMatch, error)
}

// KnownMatch describes a confirmed match. Offsets are byte offsets into the
// input. Supply either a canonical Placeholder or its ID, or both. A missing
// Kind can be supplied later through Mappings. Force applies the ForceKnown
// rules to a value eligible for that mode.
type KnownMatch struct {
	Start, End  int
	Placeholder string
	ID          string
	Kind        string
	Force       bool
}

// PlanOptions controls detection. Options.AssignID is unused during planning;
// supply the allocator to Render. KeyedContext is the name of a decoded field.
type PlanOptions struct {
	Options
	KeyedContext string
	KnownMatcher KnownMatcher
}

// MaskPlan holds one node's detection result without allocating IDs or
// accessing the mapping store. Its text and spans can contain original values.
type MaskPlan struct {
	text       string
	candidates []span
	spans      []span
	existing   []Token
	allows     func(string) bool
	include    map[string]bool
	ignore     map[string]bool
	forced     map[string]bool
}

// PlannedSpan describes a logical span to mask or suggest. A KnownID allows
// the caller to batch-load a mapping before rendering.
type PlannedSpan struct {
	detect.Finding
	Value       string
	Selected    bool
	KnownID     string
	Placeholder string
	Forced      bool
}

// Plan detects one logical node. It allocates no placeholder IDs.
func Plan(text string, opts PlanOptions) (*MaskPlan, error) {
	return buildPlan(text, opts, false)
}

// Spans returns a copy of the sorted, non-overlapping plan.
func (p *MaskPlan) Spans() []PlannedSpan {
	out := make([]PlannedSpan, 0, len(p.spans))
	for _, s := range p.spans {
		out = append(out, PlannedSpan{
			Finding: s.f, Value: p.text[s.start:s.end], Selected: s.selected,
			KnownID: s.knownID, Placeholder: s.placeholder, Forced: s.forced,
		})
	}
	return out
}

// Existing returns the placeholder byte ranges that were protected.
func (p *MaskPlan) Existing() []Token { return append([]Token(nil), p.existing...) }

// Exempts reports whether the effective Allow policy exempts this exact
// value from ordinary selection and propagation.
func (p *MaskPlan) Exempts(value string) bool { return p.allows(value) && !p.include[value] }

func (p *MaskPlan) protected(start, end int) bool {
	return overlapsTokens(p.existing, start, end)
}

func overlapsTokens(tokens []Token, start, end int) bool {
	i := sort.Search(len(tokens), func(i int) bool { return tokens[i].End > start })
	return i < len(tokens) && tokens[i].Start < end
}

// WithPropagation returns a plan with repeatable values from other nodes
// propagated into this node. Use one Known per value with the Kind chosen
// for the request. For a repeated value, its first entry is used.
func (p *MaskPlan) WithPropagation(values []Known) *MaskPlan {
	return p.withPropagation(newPropagationMatcher(values))
}

// Propagate applies one multi-pattern propagation matcher to all plans. The
// matcher is built once because a request usually contains many logical nodes.
func Propagate(plans []*MaskPlan, values []Known) []*MaskPlan {
	matcher := newPropagationMatcher(values)
	for i, plan := range plans {
		plans[i] = plan.withPropagation(matcher)
	}
	return plans
}

type propagationMatcher struct {
	matcher *valueMatcher
	known   map[string]Known
}

func newPropagationMatcher(values []Known) *propagationMatcher {
	known := make(map[string]Known, len(values))
	patterns := make([]string, 0, len(values))
	for _, k := range values {
		if _, ok := known[k.Value]; ok || !repeatable(k.Value) {
			continue
		}
		known[k.Value] = k
		patterns = append(patterns, k.Value)
	}
	return &propagationMatcher{matcher: newValueMatcher(patterns), known: known}
}

func (p *MaskPlan) withPropagation(propagation *propagationMatcher) *MaskPlan {
	if propagation == nil || propagation.matcher == nil {
		return p
	}
	var extra []span
	propagation.matcher.scan(p.text, func(v string, at, end int) bool {
		if p.ignore[v] || p.Exempts(v) || len(v) < 12 && !wholeAt(p.text, at, v) || p.protected(at, end) {
			return true
		}
		k := propagation.known[v]
		extra = append(extra, historicalSpan(at, end, k.Kind, k.Placeholder, "", "propagated", false))
		return true
	})
	if len(extra) == 0 {
		return p
	}
	next := *p
	next.candidates = slices.Concat(p.candidates, extra)
	next.spans = resolveSpans(p.text, next.candidates)
	return &next
}

func (p *MaskPlan) forcedSpans(known []Known) []span {
	var out []span
	for _, k := range known {
		v := k.Value
		if len(v) < 2 || p.allows(v) || p.forced[v] || !utf8.ValidString(v) {
			continue
		}
		p.rememberForced(v)
		for _, start := range occurrences(p.text, v, false) {
			end := start + len(v)
			if forcedAt(p.text, start, v) && !p.protected(start, end) {
				out = append(out, historicalSpan(start, end, k.Kind, k.Placeholder, "", "force-known", true))
			}
		}
	}
	return out
}

func (p *MaskPlan) rememberForced(value string) {
	if p.forced == nil {
		p.forced = make(map[string]bool)
	}
	p.forced[value] = true
}

func (p *MaskPlan) blindSpans(matcher KnownMatcher, repeated map[string]bool) ([]span, error) {
	if matcher == nil {
		return nil, nil
	}
	matches, err := matcher.Match(p.text)
	if err != nil {
		return nil, errKnownMatch
	}
	var out []span
	ids := make(map[string]string)
	for _, m := range matches {
		a, b := m.Start, m.End
		if a < 0 || b > len(p.text) || a >= b || !utf8.ValidString(p.text[a:b]) {
			return nil, errKnownMatch
		}
		if p.protected(a, b) {
			continue
		}
		v := p.text[a:b]
		origin := "known"
		if m.Force {
			if len(v) < 2 || p.allows(v) || !forcedAt(p.text, a, v) {
				continue
			}
			origin = "force-known"
			p.rememberForced(v)
		} else if len(v) < knownKeyLen || repeated[v] || p.ignore[v] || p.Exempts(v) ||
			!repeatable(v) || (len(v) < 12 && !wholeAt(p.text, a, v)) {
			continue
		}
		if m.Placeholder != "" {
			kind, id, ok := canonicalIssued(m.Placeholder)
			if !ok ||
				(m.Kind != "" && m.Kind != kind) || (m.ID != "" && m.ID != id) {
				return nil, errKnownMatch
			}
			m.Kind, m.ID = kind, id
		}
		if CheckID(m.ID) != nil || (m.Kind != "" && !ValidKind(m.Kind)) {
			return nil, errKnownMatch
		}
		if id := ids[v]; id != "" && id != m.ID {
			return nil, errKnownMatch
		}
		ids[v] = m.ID
		out = append(out, historicalSpan(a, b, m.Kind, m.Placeholder, m.ID, origin, m.Force))
	}
	return out, nil
}

func historicalSpan(a, b int, kind, placeholder, id, origin string, forced bool) span {
	return span{start: a, end: b, selected: true, placeholder: placeholder, knownID: id, forced: forced,
		f: detect.Finding{Start: a, End: b, Kind: kind, Rule: origin, Confidence: detect.High, Detector: origin}}
}

type keyedDetector string

func (keyedDetector) Name() string { return "rules" }

func (k keyedDetector) Detect(text string) ([]detect.Finding, error) {
	if f, ok := detect.KeyedValue(string(k), text); ok {
		return []detect.Finding{f}, nil
	}
	return nil, nil
}

// Mapping is one selected logical value and its assigned placeholder.
type Mapping struct {
	Value, Placeholder, Kind string
}

// RenderResult contains verified output and the mappings needed to use it.
// Existing lists recognized input tokens separately from replacements.
type RenderResult struct {
	Output   string
	New      []Mapping
	Reused   []Mapping
	Existing []string
	Check    VerifyOptions
}

// Render masks one plan against a request-local mapping view and verifies the
// result before returning it. New includes IDs allocated by this call. Any
// assignments already visible through m are reported as Reused.
func Render(plan *MaskPlan, m Mappings, assign AssignFunc) (*RenderResult, error) {
	if plan == nil || m == nil {
		return nil, ErrUnsafe
	}
	res, err := renderAnalysis(plan, m, assign, false)
	if err != nil {
		return nil, err
	}
	out := &RenderResult{Output: res.Output, Existing: res.Existing}
	for _, it := range res.Items {
		if !it.Selected {
			continue
		}
		kind := it.Kind
		if i := strings.LastIndexByte(it.Placeholder, '_'); i >= len(Prefix) {
			kind = it.Placeholder[len(Prefix):i]
		}
		entry := Mapping{Value: it.Value, Placeholder: it.Placeholder, Kind: kind}
		if it.New {
			out.New = append(out.New, entry)
		} else {
			out.Reused = append(out.Reused, entry)
		}
		out.Check.Selected = append(out.Check.Selected, it.Value)
	}
	for v := range plan.forced {
		out.Check.ForceKnown = append(out.Check.ForceKnown, v)
	}
	sort.Strings(out.Check.ForceKnown)
	return out, nil
}

// VerifyOptions lists selected values and values subject to ForceKnown's
// separate residual check. It may include values from other nodes.
type VerifyOptions struct {
	Selected   []string
	ForceKnown []string
}

// VerifyRendered checks the restoration round trip and the residual value
// rules. m must include mappings created by Render in addition to the prior
// mappings. Inputs are logical text before and after masking.
func VerifyRendered(input, output string, m Mappings, check VerifyOptions) error {
	return NewRenderVerifier(check).Verify(input, output, m)
}

// forcedAt is where a ForceKnown value is masked: at word boundaries, and
// also wherever the ordinary residual rule would see it (a repeatable value
// standing apart from letters and digits), so masking and the residual check
// in RenderVerifier always agree.
func forcedAt(text string, at int, v string) bool {
	return wordBounded(text, at, at+len(v)) || repeatable(v) && (len(v) >= 12 || wholeAt(text, at, v))
}

// RenderVerifier reuses one residual-value matcher across multiple nodes.
// Construct it once per request when the same selected values are checked on
// many logical nodes.
type RenderVerifier struct {
	modes   map[string]bool
	matcher *valueMatcher
}

// NewRenderVerifier compiles the selected and ForceKnown values into one
// residual matcher. ForceKnown takes precedence when a value appears in both
// lists.
func NewRenderVerifier(check VerifyOptions) *RenderVerifier {
	return newRenderVerifier(check.Selected, toSet(check.ForceKnown))
}

func newRenderVerifier(selected []string, forced map[string]bool) *RenderVerifier {
	modes := make(map[string]bool, len(selected)+len(forced))
	patterns := make([]string, 0, len(selected)+len(forced))
	for _, v := range selected {
		if _, ok := modes[v]; !ok {
			patterns = append(patterns, v)
		}
		modes[v] = false
	}
	for v := range forced {
		if _, ok := modes[v]; !ok {
			patterns = append(patterns, v)
		}
		modes[v] = true
	}
	return &RenderVerifier{modes: modes, matcher: newValueMatcher(patterns)}
}

// Verify checks one rendered node using the verifier's compiled residual
// matcher and the usual restoration invariant.
func (v *RenderVerifier) Verify(input, output string, m Mappings) error {
	if m == nil {
		return ErrUnsafe
	}
	if v != nil && v.matcher != nil {
		protected := FindPlaceholders(output)
		unsafe := false
		v.matcher.scan(output, func(value string, start, end int) bool {
			if v.modes[value] {
				// A forced value gets both residual checks. Existing
				// placeholders are exempt from both checks for this mode.
				if overlapsTokens(protected, start, end) {
					return true
				}
				if wordBounded(output, start, end) || repeatable(value) && (len(value) >= 12 || wholeAt(output, start, value)) {
					unsafe = true
					return false
				}
				return true
			}
			if repeatable(value) && (len(value) >= 12 || wholeAt(output, start, value)) {
				unsafe = true
				return false
			}
			return true
		})
		if unsafe {
			return ErrUnsafe
		}
	}
	if restoreText(output, m) != restoreText(input, m) {
		return ErrUnsafe
	}
	return nil
}

// HasLeakedValue applies the same residual-value rules used by Render.
// forceWordBoundary selects the ForceKnown rule, which protects placeholders.
func HasLeakedValue(text, value string, forceWordBoundary bool) bool {
	if forceWordBoundary {
		return hasForcedLeak(text, value, FindPlaceholders(text))
	}
	return repeatable(value) && len(occurrences(text, value, len(value) < 12)) > 0
}

func hasForcedLeak(text, value string, protected []Token) bool {
	if len(value) < 2 {
		return false
	}
	for _, a := range occurrences(text, value, false) {
		b := a + len(value)
		if wordBounded(text, a, b) && !overlapsTokens(protected, a, b) {
			return true
		}
	}
	return false
}
