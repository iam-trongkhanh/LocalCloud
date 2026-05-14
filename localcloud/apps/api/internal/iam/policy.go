package iam

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

type Policy struct {
	Version   string      `json:"Version"`
	Statement []Statement `json:"Statement"`
}

type Statement struct {
	Effect   string  `json:"Effect"`
	Action   Strings `json:"Action"`
	Resource Strings `json:"Resource"`
}

type Strings []string

func (s *Strings) UnmarshalJSON(b []byte) error {
	var single string
	if err := json.Unmarshal(b, &single); err == nil {
		*s = []string{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

type Decision string

const (
	Allow        Decision = "ALLOW"
	DenyExplicit Decision = "DENY_EXPLICIT"
	DenyDefault  Decision = "DENY_DEFAULT"
)

type Match struct {
	PolicyID  string    `json:"policyId,omitempty"`
	Policy    string    `json:"policy,omitempty"`
	Statement Statement `json:"statement"`
}

type Result struct {
	Decision Decision `json:"decision"`
	Matches  []Match  `json:"matches"`
}

func Parse(raw []byte) (Policy, error) {
	var p Policy
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	return p, Validate(p)
}

func Validate(p Policy) error {
	if p.Version == "" {
		return fmt.Errorf("policy Version is required")
	}
	if len(p.Statement) == 0 {
		return fmt.Errorf("policy must contain at least one statement")
	}
	for i, st := range p.Statement {
		if st.Effect != "Allow" && st.Effect != "Deny" {
			return fmt.Errorf("statement %d has invalid Effect", i)
		}
		if len(st.Action) == 0 {
			return fmt.Errorf("statement %d Action is required", i)
		}
		if len(st.Resource) == 0 {
			return fmt.Errorf("statement %d Resource is required", i)
		}
	}
	return nil
}

type NamedPolicy struct {
	ID       string
	Name     string
	Document Policy
}

func Evaluate(policies []NamedPolicy, action, resource string) Result {
	result := Result{Decision: DenyDefault}
	var allows []Match
	for _, p := range policies {
		for _, st := range p.Document.Statement {
			if !matchesAny(st.Action, action) || !matchesAny(st.Resource, resource) {
				continue
			}
			m := Match{PolicyID: p.ID, Policy: p.Name, Statement: st}
			if st.Effect == "Deny" {
				return Result{Decision: DenyExplicit, Matches: []Match{m}}
			}
			allows = append(allows, m)
		}
	}
	if len(allows) > 0 {
		result.Decision = Allow
		result.Matches = allows
	}
	return result
}

func matchesAny(patterns []string, value string) bool {
	for _, pat := range patterns {
		if pat == "*" || pat == value {
			return true
		}
		if strings.Contains(pat, "*") {
			ok, _ := path.Match(pat, value)
			if ok {
				return true
			}
			if strings.HasSuffix(pat, "*") && strings.HasPrefix(value, strings.TrimSuffix(pat, "*")) {
				return true
			}
		}
	}
	return false
}
