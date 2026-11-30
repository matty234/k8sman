package history

import (
	"fmt"
	"sort"
	"strings"
)

// maxSummary is how many one-line summaries a change keeps.
const maxSummary = 6

// summarise turns changed fields into short lines such as "image web:1.4 →
// web:1.5", "replicas 3 → 0", "label team added" or "Ready True → False
// (CrashLoopBackOff)". old and cur are the whole objects, for context.
func summarise(kind string, leaves []leaf, more int, old, cur map[string]any) []string {
	var out []string
	seen := map[string]bool{}
	emit := func(key, line string) {
		if line == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, line)
	}
	for _, l := range leaves {
		key, line := describe(kind, l, old, cur)
		if key == "" {
			key = line
		}
		emit(key, line)
	}
	n := len(out)
	if n > maxSummary {
		out = append(out[:maxSummary-1], fmt.Sprintf("and %d more changes", n-maxSummary+1+more))
	} else if more > 0 {
		out = append(out, fmt.Sprintf("and %d more fields", more))
	}
	return out
}

// describe is one leaf's line, and a key under which lines about the same
// thing (one condition, one container) are merged.
func describe(kind string, l leaf, old, cur map[string]any) (string, string) {
	p := l.path
	keys := make([]string, len(p))
	for i, s := range p {
		keys[i] = s.key
	}
	last := p[len(p)-1]
	at := func(i int, k string) bool { return len(p) > i && p[i].key == k && !p[i].elem }

	switch {
	// metadata
	case at(0, "metadata") && len(p) >= 2 && (p[1].key == "labels" || p[1].key == "annotations"):
		word := strings.TrimSuffix(p[1].key, "s")
		if len(p) == 2 {
			return "", mapLines(word, l.old, l.new)
		}
		return "", change(word+" "+p[2].key, l.old, l.new)
	case at(0, "metadata") && at(1, "deletionTimestamp"):
		if l.new != nil {
			return "", "deletion requested"
		}
		return "", "deletion cancelled"
	case at(0, "metadata") && at(1, "deletionGracePeriodSeconds"):
		return "deletion", ""
	case at(0, "metadata") && at(1, "finalizers"):
		return "", listLines("finalizer", l.old, l.new)
	case at(0, "metadata") && at(1, "ownerReferences"):
		return "owners", "owner references changed"

	// Secret and ConfigMap keys
	case (kind == "Secret" || kind == "ConfigMap") && len(p) == 2 && (p[0].key == "data" || p[0].key == "stringData" || p[0].key == "binaryData"):
		switch {
		case l.old == nil:
			return "", "key " + p[1].key + " added"
		case l.new == nil:
			return "", "key " + p[1].key + " removed"
		}
		return "", "key " + p[1].key + " changed"

	// conditions: one line per condition
	case len(p) >= 3 && p[len(p)-2].key == "conditions" && last.elem || len(p) >= 3 && p[len(p)-3].key == "conditions" && p[len(p)-2].elem:
		i := len(p) - 1
		if !last.elem {
			i--
		}
		return "cond:" + pathString(p[:i+1]), conditionLine(p[i].val, condAt(old, p[:i+1]), condAt(cur, p[:i+1]))

	// container states in pod status
	case at(0, "status") && len(p) >= 3 && strings.HasSuffix(p[1].key, "ontainerStatuses") && p[2].elem:
		name := p[2].val
		if len(p) == 3 {
			if l.new == nil {
				return "", "container " + name + " gone"
			}
			return "", "container " + name + " started"
		}
		switch p[3].key {
		case "state":
			return "cs:" + name + ":state", name + " " + stateWord(lookup(old, p[:4])) + " → " + stateWord(lookup(cur, p[:4]))
		case "restartCount":
			return "", fmt.Sprintf("%s restarts %s → %s", name, scalar(l.old), scalar(l.new))
		case "ready":
			if hasStateChange(old, cur, p[:3]) {
				return "cs:" + name + ":state", "" // said by the state line
			}
			return "", change(name+" ready", l.old, l.new)
		case "lastState", "started":
			return "cs:" + name + ":" + p[3].key, ""
		case "image":
			return "", change(name+" running image", l.old, l.new)
		}

	case at(0, "status") && at(1, "phase") && len(p) == 2:
		return "", change("phase", l.old, l.new)
	case last.key == "image" && len(p) >= 2 && p[len(p)-2].elem && strings.HasSuffix(keys[len(p)-3], "ontainers"):
		return "", change("image", l.old, l.new)
	case len(p) == 2 && at(0, "spec") && p[1].key == "replicas":
		return "", change("replicas", l.old, l.new)
	case len(p) == 2 && at(0, "status") && strings.HasSuffix(strings.ToLower(p[1].key), "replicas"):
		return "", change(words(p[1].key), l.old, l.new)
	case len(p) == 2 && at(0, "spec") && p[1].key == "unschedulable":
		if l.new == true {
			return "", "cordoned"
		}
		return "", "uncordoned"
	case at(0, "spec") && at(1, "template") && at(2, "metadata") && at(3, "annotations") && len(p) == 5 && p[4].key == "kubectl.kubernetes.io/restartedAt":
		return "", "rollout restart"
	}
	// Anything else: the path, with the values when they are short.
	return "", change(shortPath(p), l.old, l.new)
}

// shortPath drops the pod template prefix, which most workload changes share.
func shortPath(p []seg) string {
	s := pathString(p)
	for _, pre := range []string{"spec.template.spec.", "spec.jobTemplate.spec.template.spec."} {
		if strings.HasPrefix(s, pre) {
			return "pod " + strings.TrimPrefix(s, pre)
		}
	}
	return s
}

// change is "what a → b", "what set to b", "what removed" or "what changed".
func change(what string, a, b any) string {
	as, aok := short(a)
	bs, bok := short(b)
	switch {
	case a == nil && bok:
		return what + " added (" + bs + ")"
	case a == nil:
		return what + " added"
	case b == nil:
		return what + " removed"
	case aok && bok:
		return what + " " + as + " → " + bs
	}
	return what + " changed"
}

// short formats a scalar for a summary line; false for maps, lists and
// long strings.
func short(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		if len(x) > 60 || strings.Contains(x, "\n") {
			return "", false
		}
		if x == "" {
			return `""`, true
		}
		return x, true
	case map[string]any, []any:
		return "", false
	}
	return fmt.Sprint(v), true
}

func scalar(v any) string {
	if s, ok := short(v); ok {
		return s
	}
	return "∅"
}

// mapLines describes a whole labels/annotations map added or removed.
func mapLines(word string, a, b any) string {
	am, _ := a.(map[string]any)
	bm, _ := b.(map[string]any)
	var added, removed []string
	for k := range bm {
		if _, ok := am[k]; !ok {
			added = append(added, k)
		}
	}
	for k := range am {
		if _, ok := bm[k]; !ok {
			removed = append(removed, k)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	var parts []string
	if len(added) > 0 {
		parts = append(parts, plural(word, len(added))+" "+strings.Join(added, ", ")+" added")
	}
	if len(removed) > 0 {
		parts = append(parts, plural(word, len(removed))+" "+strings.Join(removed, ", ")+" removed")
	}
	return strings.Join(parts, "; ")
}

// listLines describes a list of strings (finalizers) gaining or losing items.
func listLines(word string, a, b any) string {
	al, _ := a.([]any)
	bl, _ := b.([]any)
	in := func(l []any, x any) bool {
		for _, y := range l {
			if y == x {
				return true
			}
		}
		return false
	}
	var parts []string
	for _, x := range bl {
		if !in(al, x) {
			parts = append(parts, fmt.Sprintf("%s %v added", word, x))
		}
	}
	for _, x := range al {
		if !in(bl, x) {
			parts = append(parts, fmt.Sprintf("%s %v removed", word, x))
		}
	}
	if len(parts) == 0 {
		return word + "s reordered"
	}
	return strings.Join(parts, "; ")
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// words turns "readyReplicas" into "ready replicas".
func words(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte(' ')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// lookup follows path through obj (keyed list elements included).
func lookup(obj map[string]any, path []seg) any {
	var cur any = obj
	for _, s := range path {
		if s.elem {
			l, _ := cur.([]any)
			cur = nil
			for _, x := range l {
				if m, _ := x.(map[string]any); m != nil && m[s.key] == s.val {
					cur = m
					break
				}
			}
			continue
		}
		m, _ := cur.(map[string]any)
		if m == nil {
			return nil
		}
		cur = m[s.key]
	}
	return cur
}

func condAt(obj map[string]any, path []seg) map[string]any {
	m, _ := lookup(obj, path).(map[string]any)
	return m
}

// conditionLine is "Ready True → False (CrashLoopBackOff)".
func conditionLine(typ string, a, b map[string]any) string {
	as, _ := a["status"].(string)
	bs, _ := b["status"].(string)
	reason, _ := b["reason"].(string)
	switch {
	case a == nil && b == nil:
		return ""
	case a == nil:
		as = "∅"
	case b == nil:
		return typ + " condition removed"
	}
	line := typ + " " + as + " → " + bs
	if as == bs {
		ar, _ := a["reason"].(string)
		line = typ + " " + bs + ": " + orNone(ar) + " → " + orNone(reason)
		return line
	}
	if reason != "" {
		line += " (" + reason + ")"
	}
	return line
}

func orNone(s string) string {
	if s == "" {
		return "∅"
	}
	return s
}

// stateWord is a container state: "running", "waiting (CrashLoopBackOff)",
// "terminated (Error, exit 1)".
func stateWord(v any) string {
	m, _ := v.(map[string]any)
	for _, s := range []string{"running", "waiting", "terminated"} {
		st, ok := m[s].(map[string]any)
		if !ok {
			continue
		}
		reason, _ := st["reason"].(string)
		if code, ok := st["exitCode"]; ok && s == "terminated" {
			if reason != "" {
				return fmt.Sprintf("terminated (%s, exit %v)", reason, code)
			}
			return fmt.Sprintf("terminated (exit %v)", code)
		}
		if reason != "" {
			return s + " (" + reason + ")"
		}
		return s
	}
	return "∅"
}

func hasStateChange(old, cur map[string]any, cs []seg) bool {
	p := with(cs, seg{key: "state"})
	return stateWord(lookup(old, p)) != stateWord(lookup(cur, p))
}
