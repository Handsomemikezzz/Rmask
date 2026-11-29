// Package detect finds credentials and personal information in text. It only *identifies* spans; it
// never rewrites text. Masking and restoring are deterministic and live in
// package engine, so any future detector (a heuristic, a decision model, a
// local model) plugs in by returning Findings and can never touch the output
// directly.
package detect

import "sort"

// Kinds of value a detector reports. They become part of the placeholder
// (RMASK_<KIND>_<id>), so they are upper case letters and underscores only.
const (
	KindPassword   = "PASSWORD"
	KindAPIKey     = "API_KEY"
	KindToken      = "TOKEN"
	KindSecret     = "SECRET"
	KindPrivateKey = "PRIVATE_KEY"

	// personal information (pii.go)
	KindPhone    = "PHONE"
	KindEmail    = "EMAIL"
	KindIDNumber = "ID_NUMBER"
	KindBankCard = "BANK_CARD"
)

// Confidence says how sure a detector is. The engine masks High and Medium
// by default; Low findings are offered to the user as suggestions.
type Confidence int

const (
	Low Confidence = iota + 1
	Medium
	High
)

func (c Confidence) String() string {
	switch c {
	case High:
		return "high"
	case Medium:
		return "medium"
	case Low:
		return "low"
	}
	return "unknown"
}

// Finding is one value found in a text: the byte range of the value itself
// (not its field name or quotes), what it is, and why it was found.
type Finding struct {
	Start, End int
	Kind       string
	Rule       string // which rule found it, e.g. "github-token", "field"
	Field      string // the field/key/header name it was assigned to, if any
	Confidence Confidence
	Detector   string // which detector: "rules", "heuristic", ...
}

// Detector finds values in text. Implementations must be deterministic for a
// given input and must not retain or log the text.
type Detector interface {
	Name() string
	Detect(text string) ([]Finding, error)
}

// Default is the detector set Rmask ships with: the rule-based detector and
// the entropy heuristic (whose findings are Low confidence suggestions).
func Default() []Detector {
	return []Detector{Rules{}, Heuristic{}}
}

// Sort orders findings by start, longest first, as the engine resolves them.
func Sort(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].Start != fs[j].Start {
			return fs[i].Start < fs[j].Start
		}
		if fs[i].End != fs[j].End {
			return fs[i].End > fs[j].End
		}
		return fs[i].Confidence > fs[j].Confidence
	})
}
