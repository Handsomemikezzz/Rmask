// Package authz evaluates restore privileges independently of masking policy.
package authz

import (
	"errors"
	"slices"

	"gopkg.in/yaml.v3"

	"rmask/gateway/internal/authn"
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
	Principal authn.Principal
	Endpoint  string
	ToolName  string
	Position  Position
}

// Values permits either a scalar or a non-empty sequence in YAML and JSON.
type Values []string

func (v *Values) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		*v = Values{n.Value}
		return nil
	}
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		return ErrRules
	}
	out := make(Values, len(n.Content))
	for i, item := range n.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return ErrRules
		}
		out[i] = item.Value
	}
	*v = out
	return nil
}

type Match struct {
	Role      Values `yaml:"role"`
	Principal Values `yaml:"principal"`
	KeyID     Values `yaml:"key_id"`
	Endpoint  Values `yaml:"endpoint"`
	Tool      Values `yaml:"tool"`
}
type Rule struct {
	Match  Match    `yaml:"match"`
	Where  Position `yaml:"where"`
	Action Action   `yaml:"action"`
}
type Config struct {
	Default Action `yaml:"default"`
	Rules   []Rule `yaml:"rules"`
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
				normalized, err := authn.NormalizeIdentity(v)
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
