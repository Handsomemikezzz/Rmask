package filter

import (
	"errors"
	"slices"

	"rmask/core/engine"
	"rmask/core/policy"
)

var (
	ErrPolicy           = errors.New("filter: invalid masking policy")
	ErrCredentialPolicy = errors.New("filter: credential masking cannot be weakened")
)

// CheckPolicy refuses a masking policy that weakens credential masking: a
// credential kind that is not masked, or an allow-listed value that the
// credential rules alone would mask. Shells check every policy they put in
// Settings.Policy.
func CheckPolicy(p *policy.Compiled) error {
	if p == nil {
		return ErrPolicy
	}
	cfg := p.Config()
	for _, kind := range policy.Kinds() {
		if policy.IsCredential(kind) && cfg.ActionFor(kind) != policy.Mask {
			return ErrCredentialPolicy
		}
	}
	strictConfig := cfg.Clone()
	strictConfig.Allow = nil
	strictConfig.Heuristic = false
	for _, kind := range policy.Kinds() {
		if !policy.IsCredential(kind) {
			strictConfig.Kinds[kind] = policy.Off
		}
	}
	strictConfig.Rules = slices.DeleteFunc(strictConfig.Rules, func(r policy.Rule) bool {
		return !policy.IsCredential(r.Kind)
	})
	strict, err := policy.Compile(strictConfig)
	if err != nil {
		return ErrPolicy
	}
	for _, v := range cfg.Allow {
		plan, e := engine.Plan(v, engine.PlanOptions{Options: engine.Options{CompiledPolicy: strict}})
		if e != nil {
			return ErrPolicy
		}
		for _, span := range plan.Spans() {
			if span.Selected && policy.IsCredential(span.Kind) {
				return ErrCredentialPolicy
			}
		}
	}
	return nil
}
