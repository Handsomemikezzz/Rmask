package engine

import "strings"

// MaxIssuedPlaceholderLen is the longest token in the bounded restore grammar.
const MaxIssuedPlaceholderLen = len(Prefix) + maxKindLen + 1 + IDLength

// StreamRestorer restores one logical text stream using an authorized mapping
// snapshot. It retains at most MaxIssuedPlaceholderLen-1 input bytes between
// writes. It is for sequential use with one Source; start a new restorer for
// each independent stream.
type StreamRestorer struct {
	src           Source
	pending       string
	leftAlnum     bool
	restoredCount int
	notFound      int
	kindChanged   int
}

// NewStreamRestorer starts a stream with no pending input.
func NewStreamRestorer(src Source) *StreamRestorer { return &StreamRestorer{src: src} }

// Write emits the determined segments. Stream segments have Ref=-1; a
// restored segment's Source holds the original token.
func (r *StreamRestorer) Write(chunk string) []RestoreSegment {
	if chunk == "" {
		return nil
	}
	return r.consume(r.pending+chunk, false)
}

// Flush emits the remaining segments at a normal end of stream. On abort the
// caller can discard the restorer and its pending bytes instead.
func (r *StreamRestorer) Flush() []RestoreSegment { return r.consume(r.pending, true) }

// RestoredCount returns the number of replacements emitted so far.
func (r *StreamRestorer) RestoredCount() int { return r.restoredCount }

// ProblemCounts returns aggregate counts without retaining problem text.
func (r *StreamRestorer) ProblemCounts() (notFound, kindChanged int) {
	return r.notFound, r.kindChanged
}

func (r *StreamRestorer) consume(text string, final bool) []RestoreSegment {
	var segments []RestoreSegment
	end := scanIssued(text, r.src, final, r.leftAlnum, func(seg RestoreSegment, _ string, reason string) {
		switch {
		case seg.Kind == "restored":
			r.restoredCount++
		case reason == NotFound:
			r.notFound++
		case reason == KindChanged:
			r.kindChanged++
		}
		segments = append(segments, seg)
	})
	if end > 0 {
		r.leftAlnum = isAlnum(text[end-1])
	}
	r.pending = strings.Clone(text[end:])
	return segments
}

// RestoreIssued is the whole-text counterpart to StreamRestorer. It accepts
// ASCII case variations and an eight-character alphanumeric ID containing
// a digit. A candidate outside this grammar remains literal text.
func RestoreIssued(text string, src Source) RestoreResult {
	var result RestoreResult
	var out strings.Builder
	restoredAt := make(map[string]int)
	problemAt := make(map[string]int)
	scanIssued(text, src, true, false, func(seg RestoreSegment, canonical, reason string) {
		switch seg.Kind {
		case "restored":
			i, ok := restoredAt[canonical]
			if !ok {
				i = len(result.Restored)
				restoredAt[canonical] = i
				kind := canonical[len(Prefix) : len(canonical)-IDLength-1]
				result.Restored = append(result.Restored, Restored{Placeholder: canonical, Kind: kind,
					Review: strings.ContainsAny(seg.Text, "\"'\\ \t\r\n")})
			}
			result.Restored[i].Count++
			seg.Ref = i
		case "problem":
			key := reason + "\x00" + seg.Text
			i, ok := problemAt[key]
			if !ok {
				i = len(result.Problems)
				problemAt[key] = i
				result.Problems = append(result.Problems, Problem{Text: seg.Text, Reason: reason})
			}
			result.Problems[i].Count++
			seg.Ref = i
		}
		out.WriteString(seg.Text)
		result.Segments = append(result.Segments, seg)
	})
	result.Output = out.String()
	return result
}

func scanIssued(text string, src Source, final, leftAlnum bool, emit func(RestoreSegment, string, string)) int {
	plain := func(start, end int) {
		if start < end {
			emit(RestoreSegment{Text: text[start:end], Kind: "text", Ref: -1}, "", "")
		}
	}
	last := 0
	for i := 0; i < len(text); {
		if text[i] != 'r' && text[i] != 'R' {
			i++
			continue
		}
		n, pending := issuedEnd(text[i:])
		if n == 0 {
			if pending && !final {
				plain(last, i)
				return i
			}
			i++
			continue
		}
		raw := text[i : i+n]
		id := strings.ToLower(raw[n-IDLength:])
		p := Format(strings.ToUpper(raw[len(Prefix):n-IDLength-1]), id)
		if value, ok := src.ValueOf(p); ok {
			plain(last, i)
			emit(RestoreSegment{Text: value, Kind: "restored", Ref: -1, Source: raw}, p, "")
			last = i + n
		} else {
			reason := NotFound
			if other, ok := src.PlaceholderByID(id); ok && other != p {
				reason = KindChanged
			} else if (i == 0 && leftAlnum) || (i > 0 && isAlnum(text[i-1])) {
				reason = ""
			}
			if reason != "" {
				plain(last, i)
				emit(RestoreSegment{Text: raw, Kind: "problem", Ref: -1}, p, reason)
				last = i + n
			}
		}
		i += n
	}
	plain(last, len(text))
	return len(text)
}

// issuedEnd scans at one possible start. Once an ID contains a digit, no
// longer Kind could swallow that ID, so a complete match can be emitted
// immediately without looking at the byte after it.
func issuedEnd(text string) (length int, pending bool) {
	for i := range len(Prefix) {
		if i == len(text) {
			return 0, true
		}
		b := text[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b != Prefix[i] {
			return 0, false
		}
	}

	letter := false
	for i := len(Prefix); i <= len(Prefix)+maxKindLen; i++ {
		if i == len(text) {
			return 0, true
		}
		b := text[i]
		if isAlnum(b) && !isDigit(b) {
			letter = true
			continue
		}
		if b != '_' || !letter {
			return 0, false
		}
		letter = false
		id := text[i+1 : min(len(text), i+1+IDLength)]
		digit := false
		j := 0
		for j < len(id) && isAlnum(id[j]) {
			digit = digit || isDigit(id[j])
			j++
		}
		if j == IDLength && digit {
			return i + 1 + IDLength, false
		}
		if j < IDLength && j == len(id) {
			return 0, true
		}
	}
	return 0, false
}
