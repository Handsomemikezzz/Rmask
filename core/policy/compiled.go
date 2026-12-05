package policy

import (
	"iter"
	"regexp"
	"slices"
)

// Compiled is a normalized policy snapshot safe for concurrent reads.
type Compiled struct {
	config Config
	allow  map[string]bool
	rules  []CompiledRule
}

// Compile normalizes a private copy, validates it and compiles each regular
// expression once. Later changes to cfg do not affect the returned snapshot.
func Compile(cfg Config) (*Compiled, error) {
	cfg = cfg.Normalize()
	p := &Compiled{config: cfg}
	// Validate the limits before allocating the compiled rule table.
	if len(cfg.Rules) <= MaxRules {
		p.rules = make([]CompiledRule, len(cfg.Rules))
	}
	if err := cfg.validate(func(i int, re *regexp.Regexp) { p.rules[i].regex = re }); err != nil {
		return nil, err
	}
	for i, r := range cfg.Rules {
		p.rules[i].rule = r
	}
	p.allow = make(map[string]bool, len(cfg.Allow))
	for _, value := range cfg.Allow {
		p.allow[value] = true
	}
	return p, nil
}

// Config returns a copy of the normalized policy.
func (p *Compiled) Config() Config { return p.config.Clone() }

// ActionFor reports the configured action for kind.
func (p *Compiled) ActionFor(kind string) Action { return p.config.ActionFor(kind) }

// Heuristic reports whether the default entropy detector is enabled.
func (p *Compiled) Heuristic() bool { return p.config.Heuristic }

// Allows reports whether the policy exempts this exact value.
func (p *Compiled) Allows(value string) bool { return p.allow[value] }

// Terms returns a read-only iterator and the two matching options.
func (p *Compiled) Terms() (terms iter.Seq[string], ignoreCase, wholeWord bool) {
	return slices.Values(p.config.Terms), p.config.TermsIgnoreCase, p.config.TermsWholeWord
}

// Rules iterates over the compiled rules in policy order.
func (p *Compiled) Rules() iter.Seq[CompiledRule] { return slices.Values(p.rules) }

// CompiledRule is a rule and its private, immutable regular expression.
type CompiledRule struct {
	rule  Rule
	regex *regexp.Regexp
}

// Rule returns the rule's definition by value.
func (r CompiledRule) Rule() Rule { return r.rule }

// FindAllStringSubmatchIndex matches a regex rule. Prefix rules return no
// matches here and should be applied using their prefix definition.
func (r CompiledRule) FindAllStringSubmatchIndex(text string, n int) [][]int {
	if r.regex == nil {
		return nil
	}
	return r.regex.FindAllStringSubmatchIndex(text, n)
}
