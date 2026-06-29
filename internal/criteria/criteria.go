// Package criteria loads and validates the user-supplied approval criteria.
//
// Criteria are provided as a JSON array, where each entry describes a class of
// change and whether matching it should authorise an approval:
//
//	[
//	  { "name": "docs-only",  "description": "Only documentation files change", "approve": true },
//	  { "name": "touches-ci", "description": "Modifies CI/CD config",           "approve": false }
//	]
package criteria

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Criterion is a single approval rule. Name and Description are shown to the
// LLM so it can decide whether a PR matches; Approve and AltToken are applied
// deterministically in Go and are never sent to the model.
type Criterion struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Approve     bool   `json:"approve"`
	// AltToken, when true on a matched approving criterion, causes the approving
	// review to be submitted with the alternative GitHub token (GITHUB_ALT_TOKEN)
	// instead of the primary one. It has no effect on rejecting criteria.
	AltToken bool `json:"altToken"`
}

// RequiresAltToken reports whether any criterion opts into the alternative
// token, so startup can require GITHUB_ALT_TOKEN to be configured.
func RequiresAltToken(all []Criterion) bool {
	for _, c := range all {
		if c.AltToken {
			return true
		}
	}
	return false
}

// Load reads, parses and validates the criteria file at path.
func Load(path string) ([]Criterion, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read criteria file %q: %w", path, err)
	}
	return Parse(data)
}

// Parse validates raw JSON criteria content. It is split from Load so it can be
// unit-tested without touching the filesystem.
func Parse(data []byte) ([]Criterion, error) {
	var list []Criterion
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("parse criteria JSON: %w", err)
	}

	if len(list) == 0 {
		return nil, fmt.Errorf("criteria file must contain at least one criterion")
	}

	seen := make(map[string]struct{}, len(list))
	for i, c := range list {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return nil, fmt.Errorf("criterion #%d: name must not be empty", i+1)
		}
		if strings.TrimSpace(c.Description) == "" {
			return nil, fmt.Errorf("criterion %q: description must not be empty", name)
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("duplicate criterion name %q", name)
		}
		seen[name] = struct{}{}
	}
	return list, nil
}

// Decision is the outcome of applying the "any reject wins" rule to the set of
// criteria a PR matched.
type Decision struct {
	Approve     bool     // true => approve + merge
	UseAltToken bool     // true => submit the approving review with the alternative token
	Reason      string   // human-readable explanation, always set
	Matched     []string // names of criteria the PR matched
}

// Decide applies the "any reject wins" rule:
//
//   - if any matched criterion has Approve == false  -> reject
//   - else if at least one matched criterion has Approve == true -> approve
//   - else (nothing matched) -> reject (nothing authorised the approval)
//
// matchedNames that don't correspond to a known criterion are ignored.
func Decide(all []Criterion, matchedNames []string) Decision {
	byName := make(map[string]Criterion, len(all))
	for _, c := range all {
		byName[c.Name] = c
	}

	var matched []string
	var rejecters, approvers []string
	useAlt := false
	for _, name := range matchedNames {
		c, ok := byName[name]
		if !ok {
			continue
		}
		matched = append(matched, name)
		if c.Approve {
			approvers = append(approvers, name)
			if c.AltToken {
				useAlt = true
			}
		} else {
			rejecters = append(rejecters, name)
		}
	}

	switch {
	case len(rejecters) > 0:
		return Decision{
			Approve: false,
			Matched: matched,
			Reason:  fmt.Sprintf("rejected: matched blocking criteria [%s]", strings.Join(rejecters, ", ")),
		}
	case len(approvers) > 0:
		reason := fmt.Sprintf("approved: matched [%s] with no blocking criteria", strings.Join(approvers, ", "))
		if useAlt {
			reason += " (using alternative token)"
		}
		return Decision{
			Approve:     true,
			UseAltToken: useAlt,
			Matched:     matched,
			Reason:      reason,
		}
	default:
		return Decision{
			Approve: false,
			Matched: matched,
			Reason:  "skipped: no criteria matched",
		}
	}
}
