// Package authz evaluates restore privileges independently of masking policy.
package authz

import (
	"errors"
	"slices"

	"rmask/llm/identity"
)

type Position string

const (
	PositionText     Position = "text"
	PositionToolArgs Position = "tool_args"
)

type Action string

const (
	ActionRestore Action = "restore"
	ActionMasked  Action = "masked"
)

var ErrRules = errors.New("authz: invalid restoration rule")

type RestoreQuery struct {
	Principal identity.Principal
	Endpoint  string
	ToolName  string
	Position  Position
}

// Values lists accepted values for one match dimension; empty matches any.
// Configuration decoding (scalar or sequence) belongs to the caller.
type Values []string

type Match struct {
	Role      Values
	Principal Values
	KeyID     Values
	Endpoint  Values
	Tool      Values
}
type Rule struct {
	Match  Match
	Where  Position
	Action Action
}
type Config struct {
	Default Action
	Rules   []Rule
}
type Policy struct {
	fallback Action
	rules    []Rule
}

// Compile validates independent restore rules. The first matching rule wins.
func Compile(c Config) (*Policy, error) {
	if c.Default == "" {
		c.Default = ActionRestore
	}
	valid := func(a Action) bool { return a == ActionRestore || a == ActionMasked }
	if !valid(c.Default) {
		return nil, ErrRules
	}
	p := &Policy{fallback: c.Default, rules: make([]Rule, len(c.Rules))}
	for i, r := range c.Rules {
		if !valid(r.Action) || (r.Where != "" && r.Where != PositionText && r.Where != PositionToolArgs) {
			return nil, ErrRules
		}
		for _, part := range []*Values{&r.Match.Role, &r.Match.Principal, &r.Match.KeyID, &r.Match.Endpoint, &r.Match.Tool} {
			for _, v := range *part {
				normalized, err := identity.NormalizeIdentity(v)
				if err != nil || normalized != v || v == "" {
					return nil, ErrRules
				}
			}
			*part = slices.Clone(*part)
		}
		p.rules[i] = r
	}
	return p, nil
}
func matches(v Values, s string) bool { return len(v) == 0 || slices.Contains(v, s) }
func (p *Policy) Decide(q RestoreQuery) Action {
	if q.Position != PositionText && (q.Position != PositionToolArgs || q.ToolName == "") {
		return ActionMasked
	}
	for _, r := range p.rules {
		if r.Where != "" && r.Where != q.Position {
			continue
		}
		m := r.Match
		role := len(m.Role) == 0
		for _, v := range q.Principal.Roles {
			role = role || slices.Contains(m.Role, v)
		}
		if role && matches(m.Principal, q.Principal.PrincipalID) && matches(m.KeyID, q.Principal.KeyID) &&
			matches(m.Endpoint, q.Endpoint) && matches(m.Tool, q.ToolName) {
			return r.Action
		}
	}
	return p.fallback
}
