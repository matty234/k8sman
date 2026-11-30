package security

import (
	"slices"
	"strings"
)

// IgnoreRule hides findings the user has decided to accept, per kube
// context. It applies to a finding whose Check equals Check:
//   - with no Kind and Name, to every such finding (in Namespace, if set,
//     otherwise everywhere);
//   - with Kind and Name, to one target object (Namespace, if set, being the
//     object's). A finding is ignored by such rules only when every one of
//     its objects is covered, so a target that joins the finding later
//     brings it back.
type IgnoreRule struct {
	Check     string `json:"check"`
	Namespace string `json:"namespace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Reason    string `json:"reason,omitempty"`
	At        string `json:"at,omitempty"` // RFC3339
	// By is who added the rule: "" for the user in the app, "claude" for
	// Claude Code through the MCP server.
	By string `json:"by,omitempty"`
	// Finding and Accepted pin a rule to one finding as it was when ignored
	// (image CVEs): the rule applies only to the finding with ID Finding, and
	// only while every entry of its Fingerprint is in Accepted, so a new CVE
	// brings the finding back.
	Finding  string   `json:"finding,omitempty"`
	Accepted []string `json:"accepted,omitempty"`
}

// SameTarget reports whether r and o hide the same findings (ignoring the
// reason, time and author).
func (r IgnoreRule) SameTarget(o IgnoreRule) bool {
	return r.Check == o.Check && r.Namespace == o.Namespace && r.Kind == o.Kind && r.Name == o.Name && r.Finding == o.Finding
}

// accepts reports whether r's pin (if any) covers f as it is now.
func (r IgnoreRule) accepts(f Finding) bool {
	if r.Finding == "" {
		return true
	}
	if r.Finding != f.ID {
		return false
	}
	for _, x := range f.Fingerprint {
		if !slices.Contains(r.Accepted, x) {
			return false
		}
	}
	return true
}

// Ignoring returns the rule that ignores f, if any.
func Ignoring(rules []IgnoreRule, f Finding) (IgnoreRule, bool) {
	var objRules []IgnoreRule
	for _, r := range rules {
		if r.Check == "" || r.Check != f.Check || !r.accepts(f) {
			continue
		}
		if r.Kind == "" && r.Name == "" {
			if r.Namespace == "" || r.Namespace == f.Namespace {
				return r, true
			}
			continue
		}
		objRules = append(objRules, r)
	}
	if len(f.Objects) == 0 {
		return IgnoreRule{}, false
	}
	var first IgnoreRule
	for i, o := range f.Objects {
		j := slices.IndexFunc(objRules, func(r IgnoreRule) bool {
			return r.Kind == o.Kind && r.Name == o.Name && (r.Namespace == "" || r.Namespace == o.Namespace)
		})
		if j < 0 {
			return IgnoreRule{}, false
		}
		if i == 0 {
			first = objRules[j]
		}
	}
	return first, true
}

// IgnoredFinding is a finding hidden by Rule.
type IgnoredFinding struct {
	Finding
	Rule IgnoreRule `json:"rule"`
}

// ApplyIgnores moves the findings matched by rules from res.Findings to
// res.Ignored and recomputes the categories and score, so they count only
// what is left. It is applied to a finished Result, never inside a shared
// scan.
func ApplyIgnores(res *Result, rules []IgnoreRule) {
	if len(rules) == 0 {
		return
	}
	kept := res.Findings[:0:0]
	for _, f := range res.Findings {
		if r, ok := Ignoring(rules, f); ok {
			res.Ignored = append(res.Ignored, IgnoredFinding{Finding: f, Rule: r})
		} else {
			kept = append(kept, f)
		}
	}
	res.Findings = kept
	summarise(res)
}

// PruneImageIgnores drops the pinned image rules (see IgnoreRule.Finding)
// whose image no workload runs any more: after a tag bump the old rule
// matches nothing. It only judges from a complete, cluster-wide result
// (res.Namespace "", nothing pending) and only rules in its scope (system
// namespaces need IncludeSystem). A finding missing while the image still
// runs (its report deleted for a rescan) doesn't count. Reports whether
// any rule was dropped.
func PruneImageIgnores(res *Result, rules []IgnoreRule) ([]IgnoreRule, bool) {
	if res.Namespace != "" || len(res.Pending) > 0 {
		return rules, false
	}
	running := map[string]bool{}
	for _, img := range res.Images {
		running[img.Image] = true
	}
	kept := slices.DeleteFunc(slices.Clone(rules), func(r IgnoreRule) bool {
		img, ok := strings.CutPrefix(r.Finding, "images.vulnerable/")
		return ok && r.Check == "images.vulnerable" && (res.IncludeSystem || !systemNamespaces[r.Namespace]) && !running[img]
	})
	return kept, len(kept) != len(rules)
}
