// Package policy is what a user decides about detection: which kinds of value
// are masked, suggested or left alone, words that are always masked, values
// that never are, and custom rules. It is plain data plus validation; package
// engine applies it and Store keeps it encrypted.
//
// The lists may themselves be sensitive (a customer's name, an internal
// hostname), so nothing here puts a term, value or pattern into an error.
package policy

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"rmask/core/detect"
)

// Action is what happens to a value of some kind.
type Action string

const (
	Mask    Action = "mask"    // masked
	Suggest Action = "suggest" // shown as an unselected suggestion
	Off     Action = "off"     // not reported
)

// Rule is a custom detection rule. Prefix rules mask a token that starts with
// Pattern; regex rules mask what the expression matches (its first group if
// it has one and the group matched something).
type Rule struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Match   string `json:"match"` // "prefix" or "regex"
	Pattern string `json:"pattern"`
}

const (
	MatchPrefix = "prefix"
	MatchRegex  = "regex"
)

// Config is the whole policy. The zero value is not a valid policy; start
// from Default.
type Config struct {
	Kinds           map[string]Action `json:"kinds"`           // missing kinds are masked
	Heuristic       bool              `json:"heuristic"`       // suggest random-looking strings
	Terms           []string          `json:"terms"`           // always masked
	TermsIgnoreCase bool              `json:"termsIgnoreCase"` // ASCII letters only
	TermsWholeWord  bool              `json:"termsWholeWord"`
	Allow           []string          `json:"allow"` // never masked: exact values
	Rules           []Rule            `json:"rules"`
}

// Limits.
const (
	MinEntryLen = 2
	MaxEntryLen = 256 // bytes
	MaxEntries  = 1000
	MaxRules    = 100
	MaxNameLen  = 64
	MinPattern  = 2   // characters
	MaxPattern  = 512 // bytes
)

// Kinds are the kinds of value Rmask detects, in display order.
func Kinds() []string {
	return []string{
		detect.KindPassword, detect.KindAPIKey, detect.KindToken, detect.KindSecret, detect.KindPrivateKey,
		detect.KindPhone, detect.KindEmail, detect.KindIDNumber, detect.KindBankCard,
	}
}

// IsCredential says a kind is a credential; those can never be turned off.
func IsCredential(kind string) bool {
	switch kind {
	case detect.KindPassword, detect.KindAPIKey, detect.KindToken, detect.KindSecret, detect.KindPrivateKey:
		return true
	}
	return false
}

func validKind(kind string) bool {
	for _, k := range Kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// Default masks every kind and suggests random-looking strings.
func Default() Config {
	c := Config{
		Kinds:          map[string]Action{},
		Heuristic:      true,
		TermsWholeWord: true,
		Terms:          []string{},
		Allow:          []string{},
		Rules:          []Rule{},
	}
	for _, k := range Kinds() {
		c.Kinds[k] = Mask
	}
	return c
}

// ActionFor is what happens to findings of a kind; a kind not listed is masked.
func (c *Config) ActionFor(kind string) Action {
	if a, ok := c.Kinds[kind]; ok && a != "" {
		return a
	}
	return Mask
}

// Clone is a copy that shares nothing with c.
func (c Config) Clone() Config {
	out := c
	out.Kinds = make(map[string]Action, len(c.Kinds))
	for k, a := range c.Kinds {
		out.Kinds[k] = a
	}
	out.Terms = append([]string{}, c.Terms...)
	out.Allow = append([]string{}, c.Allow...)
	out.Rules = append([]Rule{}, c.Rules...)
	return out
}

// Normalize returns a copy with surrounding white space removed, empty and
// repeated entries dropped (order kept), empty actions read as mask, and every
// kind present. It does not hide mistakes: unknown kinds and actions stay for
// Validate to refuse.
func (c Config) Normalize() Config {
	out := c.Clone()
	for k, a := range out.Kinds {
		if a == "" {
			out.Kinds[k] = Mask
		}
	}
	for _, k := range Kinds() {
		if _, ok := out.Kinds[k]; !ok {
			out.Kinds[k] = Mask
		}
	}
	out.Terms = cleanList(out.Terms)
	out.Allow = cleanList(out.Allow)
	rules := out.Rules[:0]
	for _, r := range out.Rules {
		r.Name = strings.TrimSpace(r.Name)
		r.Kind = strings.TrimSpace(r.Kind)
		r.Match = strings.TrimSpace(r.Match)
		if r.Match != MatchRegex { // a regular expression's spaces count
			r.Pattern = strings.TrimSpace(r.Pattern)
		}
		if r.Name == "" && r.Pattern == "" {
			continue
		}
		rules = append(rules, r)
	}
	out.Rules = rules
	return out
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// Errors from Validate. They never contain a term, value, name or pattern.
// Rule errors are numbered from 1 in the order of Config.Rules.
var (
	ErrCredentialOff = errors.New("credential kinds cannot be turned off")
	ErrUnknownKind   = errors.New("unknown detection kind")
	ErrUnknownAction = errors.New("unknown action")
	ErrTermShort     = errors.New("term is too short")
	ErrTermLong      = errors.New("term is too long")
	ErrTooMany       = errors.New("too many entries")
	ErrTooManyRules  = errors.New("too many rules")
)

// Validate checks the policy and returns the first problem found.
func (c Config) Validate() error {
	return c.validate(nil)
}

func (c Config) validate(keepRegex func(int, *regexp.Regexp)) error {
	kinds := make([]string, 0, len(c.Kinds))
	for k := range c.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if !validKind(k) {
			return ErrUnknownKind
		}
		switch c.Kinds[k] {
		case Mask, Suggest, "":
		case Off:
			if IsCredential(k) {
				return ErrCredentialOff
			}
		default:
			return ErrUnknownAction
		}
	}
	for _, list := range [][]string{c.Terms, c.Allow} {
		if len(list) > MaxEntries {
			return ErrTooMany
		}
		for _, s := range list {
			if len(s) < MinEntryLen {
				return ErrTermShort
			}
			if len(s) > MaxEntryLen {
				return ErrTermLong
			}
		}
	}
	if len(c.Rules) > MaxRules {
		return ErrTooManyRules
	}
	for i, r := range c.Rules {
		n := i + 1
		if l := utf8.RuneCountInString(r.Name); l < 1 || l > MaxNameLen {
			return fmt.Errorf("rule %d: the name must be 1 to %d characters", n, MaxNameLen)
		}
		if !validKind(r.Kind) {
			return fmt.Errorf("rule %d: unknown kind", n)
		}
		if utf8.RuneCountInString(r.Pattern) < MinPattern || len(r.Pattern) > MaxPattern {
			return fmt.Errorf("rule %d: the pattern must be %d to %d characters", n, MinPattern, MaxPattern)
		}
		switch r.Match {
		case MatchPrefix:
		case MatchRegex:
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				return fmt.Errorf("rule %d: invalid regular expression", n)
			}
			if re.MatchString("") {
				return fmt.Errorf("rule %d: pattern matches empty text", n)
			}
			if keepRegex != nil {
				keepRegex(i, re)
			}
		default:
			return fmt.Errorf("rule %d: unknown match type", n)
		}
	}
	return nil
}
