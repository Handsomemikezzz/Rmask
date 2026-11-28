package engine

import (
	"strings"

	"rmask/core/detect"
)

// Source is what Restore reads mappings from.
type Source interface {
	ValueOf(placeholder string) (string, bool)
	PlaceholderByID(id string) (string, bool)
}

// Why a placeholder-like token was not restored.
const (
	NotFound    = "not-found"    // no mapping (deleted, evicted, or made elsewhere)
	KindChanged = "kind-changed" // the id is known but its kind label was edited
	Damaged     = "damaged"      // starts like a placeholder but is not a whole one
)

// Restored is one placeholder that was put back.
type Restored struct {
	Placeholder string `json:"placeholder"`
	Kind        string `json:"kind"`
	Count       int    `json:"count"`
	// Review is set when the value has quotes, backslashes or whitespace: if
	// the agent moved it into another format, its quoting may need a look.
	Review bool `json:"review"`
}

// Problem is a placeholder-like token that was left as written.
type Problem struct {
	Text   string `json:"text"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// RestoreSegment is a run of the restored text. Kind is "text", "restored"
// (Text is the value; Ref indexes Restored) or "problem" (Ref indexes Problems).
type RestoreSegment struct {
	Text   string `json:"text"`
	Kind   string `json:"kind"`
	Ref    int    `json:"ref"`
	Source string `json:"source,omitempty"` // for "restored": the placeholder as written
}

type RestoreResult struct {
	Output   string           `json:"output"`
	Segments []RestoreSegment `json:"segments"`
	Restored []Restored       `json:"restored"`
	Problems []Problem        `json:"problems"`
}

// Restore puts values back for every placeholder in text that names a
// mapping, and leaves everything else exactly as written: whatever the agent
// changed around a placeholder (field names, structure, formatting) stays
// changed. A token that is not a known placeholder is left as written and
// reported, never guessed.
func Restore(text string, src Source) RestoreResult {
	var res RestoreResult
	tokens := FindPlaceholders(text)
	restoredAt := map[string]int{}
	problemAt := map[string]int{}

	type cut struct {
		start, end int
		seg        RestoreSegment
	}
	var cuts []cut
	problem := func(t Token, reason string) {
		key := reason + "\x00" + t.Text
		i, ok := problemAt[key]
		if !ok {
			i = len(res.Problems)
			problemAt[key] = i
			res.Problems = append(res.Problems, Problem{Text: t.Text, Reason: reason})
		}
		res.Problems[i].Count++
		cuts = append(cuts, cut{t.Start, t.End, RestoreSegment{Text: t.Text, Kind: "problem", Ref: i}})
	}

	for _, t := range tokens {
		v, ok := src.ValueOf(t.Canonical)
		if !ok {
			if p, known := src.PlaceholderByID(t.ID); known && p != t.Canonical {
				problem(t, KindChanged)
			} else if t.Start > 0 && isAlnum(text[t.Start-1]) {
				continue // inside a longer word, and unknown: not a placeholder
			} else {
				problem(t, NotFound)
			}
			continue
		}
		i, seen := restoredAt[t.Canonical]
		if !seen {
			i = len(res.Restored)
			restoredAt[t.Canonical] = i
			res.Restored = append(res.Restored, Restored{Placeholder: t.Canonical, Kind: t.Kind, Review: strings.ContainsAny(v, "\"'\\ \t\r\n")})
		}
		res.Restored[i].Count++
		cuts = append(cuts, cut{t.Start, t.End, RestoreSegment{Text: v, Kind: "restored", Ref: i, Source: t.Text}})
	}
	for _, t := range findDamaged(text, tokens) {
		problem(t, Damaged)
	}
	// cuts are made in text order; damaged ones never overlap tokens
	sortCuts := func() {
		for i := 1; i < len(cuts); i++ {
			for j := i; j > 0 && cuts[j].start < cuts[j-1].start; j-- {
				cuts[j], cuts[j-1] = cuts[j-1], cuts[j]
			}
		}
	}
	sortCuts()

	var out strings.Builder
	last := 0
	for _, c := range cuts {
		if c.start < last {
			continue
		}
		if last < c.start {
			res.Segments = append(res.Segments, RestoreSegment{Text: text[last:c.start], Kind: "text", Ref: -1})
			out.WriteString(text[last:c.start])
		}
		res.Segments = append(res.Segments, c.seg)
		out.WriteString(c.seg.Text)
		last = c.end
	}
	if last < len(text) {
		res.Segments = append(res.Segments, RestoreSegment{Text: text[last:], Kind: "text", Ref: -1})
		out.WriteString(text[last:])
	}
	res.Output = out.String()
	return res
}

// restoreText is Restore's output alone.
func restoreText(text string, src Source) string { return Restore(text, src).Output }

// Redact removes every secret the detectors find with High or Medium
// confidence, for good, as [REDACTED:KIND]: for logs and anything kept rather
// than sent. Nothing is remembered. If a detector fails, nothing of the text
// is returned.
func Redact(text string) string {
	if len(text) > MaxInput {
		return "[REDACTED: text too large to scan]"
	}
	var spans []span
	for _, d := range detect.Default() {
		fs, err := d.Detect(text)
		if err != nil {
			return "[REDACTED: scan failed]"
		}
		for _, f := range fs {
			if f.Confidence >= detect.Medium && f.End > f.Start {
				spans = append(spans, span{start: f.Start, end: f.End, f: f, selected: true})
			}
		}
	}
	// repeats of a found value go too
	var extra []span
	for _, s := range spans {
		v := text[s.start:s.end]
		if repeatable(v) {
			for _, at := range occurrences(text, v, len(v) < 12) {
				extra = append(extra, span{start: at, end: at + len(v), f: s.f, selected: true})
			}
		}
	}
	spans = merge(text, append(spans, extra...))
	var out strings.Builder
	last := 0
	for _, s := range spans {
		out.WriteString(text[last:s.start])
		out.WriteString("[REDACTED:" + s.f.Kind + "]")
		last = s.end
	}
	out.WriteString(text[last:])
	return out.String()
}
