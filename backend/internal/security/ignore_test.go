package security

import "testing"

func TestApplyIgnores(t *testing.T) {
	f := func(check, ns, kind, name, sev string) Finding {
		return Finding{ID: check + "/" + ns + "/" + name, Check: check, Severity: sev, Category: CatRBAC, Namespace: ns, Objects: []ObjectRef{{Kind: kind, Name: name, Namespace: ns}}}
	}
	mk := func() *Result {
		res := &Result{Ignored: []IgnoredFinding{}, Findings: []Finding{
			f("rbac.cluster-admin", "a", "RoleBinding", "x", Critical),
			f("rbac.cluster-admin", "a", "RoleBinding", "y", Critical),
			f("rbac.cluster-admin", "b", "RoleBinding", "x", Critical),
			f("rbac.wildcard", "a", "Role", "r", Medium),
			{ID: "images.vulnerable/nginx", Check: "images.vulnerable", Severity: High, Category: CatImages, Namespace: "a", Objects: []ObjectRef{{Kind: "Deployment", Name: "web", Namespace: "a"}}, Fingerprint: []string{"CVE-1", "CVE-2"}},
			{ID: "rbac.multi", Check: "rbac.multi", Severity: High, Category: CatRBAC, Objects: []ObjectRef{{Kind: "Namespace", Name: "n1"}, {Kind: "Namespace", Name: "n2"}}},
		}}
		summarise(res)
		return res
	}
	before := mk().Score
	for _, c := range []struct {
		name    string
		rules   []IgnoreRule
		ignored int
	}{
		{"this finding", []IgnoreRule{{Check: "rbac.cluster-admin", Namespace: "a", Kind: "RoleBinding", Name: "x"}}, 1},
		{"check in namespace", []IgnoreRule{{Check: "rbac.cluster-admin", Namespace: "a"}}, 2},
		{"check everywhere", []IgnoreRule{{Check: "rbac.cluster-admin"}}, 3},
		{"one of two objects", []IgnoreRule{{Check: "rbac.multi", Kind: "Namespace", Name: "n1"}}, 0},
		{"every object", []IgnoreRule{{Check: "rbac.multi", Kind: "Namespace", Name: "n1"}, {Check: "rbac.multi", Kind: "Namespace", Name: "n2"}}, 1},
		{"image, CVEs accepted", []IgnoreRule{{Check: "images.vulnerable", Namespace: "a", Kind: "Deployment", Name: "web", Finding: "images.vulnerable/nginx", Accepted: []string{"CVE-1", "CVE-2", "CVE-0"}}}, 1},
		{"image, new CVE", []IgnoreRule{{Check: "images.vulnerable", Namespace: "a", Kind: "Deployment", Name: "web", Finding: "images.vulnerable/nginx", Accepted: []string{"CVE-1"}}}, 0},
		{"other image", []IgnoreRule{{Check: "images.vulnerable", Namespace: "a", Kind: "Deployment", Name: "web", Finding: "images.vulnerable/redis", Accepted: []string{"CVE-1", "CVE-2"}}}, 0},
		{"no match", []IgnoreRule{{Check: "rbac.other"}}, 0},
	} {
		res := mk()
		ApplyIgnores(res, c.rules)
		if len(res.Ignored) != c.ignored || len(res.Findings)+c.ignored != 6 {
			t.Errorf("%s: %d ignored, %d left", c.name, len(res.Ignored), len(res.Findings))
			continue
		}
		total := 0
		for _, cat := range res.Categories {
			total += cat.Total
		}
		if total != len(res.Findings) {
			t.Errorf("%s: categories total %d, want %d", c.name, total, len(res.Findings))
		}
		if c.ignored > 0 && (res.Score <= before || !res.Ignored[0].Rule.SameTarget(c.rules[0])) {
			t.Errorf("%s: score %d (was %d), rule %+v", c.name, res.Score, before, res.Ignored[0].Rule)
		}
	}
}

func TestPruneImageIgnores(t *testing.T) {
	pin := func(ns, img string) IgnoreRule {
		return IgnoreRule{Check: "images.vulnerable", Namespace: ns, Kind: "Deployment", Name: "web", Finding: "images.vulnerable/" + img, Accepted: []string{"CVE-1"}}
	}
	rules := []IgnoreRule{pin("a", "nginx:1"), pin("a", "nginx:0"), pin("kube-system", "coredns:0"), {Check: "rbac.wildcard"}}
	res := &Result{Images: []ImageSummary{{Image: "nginx:1"}}}
	kept, pruned := PruneImageIgnores(res, rules)
	if !pruned || len(kept) != 3 || kept[0].Finding != "images.vulnerable/nginx:1" || kept[1].Namespace != "kube-system" {
		t.Errorf("kept %+v", kept)
	}
	// A scoped or incomplete result judges nothing.
	for _, r := range []*Result{{Namespace: "a"}, {Pending: []string{"images"}}} {
		if _, pruned := PruneImageIgnores(r, rules); pruned {
			t.Errorf("pruned from %+v", r)
		}
	}
}
