package history

import (
	"encoding/json"
	"time"
)

// Attribution: who made a change, from the new object's managedFields.
// Server-side field management records, per manager (and operation and
// subresource), the fields it last set and when. The manager whose fields
// cover the changed paths most closely, latest first, is the best answer
// the API offers ("kubectl-client-side-apply", "argocd-controller",
// "kube-controller-manager", "kubelet").

type manager struct {
	name, operation, subresource string
	time                         time.Time
	fields                       map[string]any // fieldsV1
}

func managersOf(raw []any) []manager {
	out := make([]manager, 0, len(raw))
	for _, x := range raw {
		m, _ := x.(map[string]any)
		if m == nil {
			continue
		}
		e := manager{}
		e.name, _ = m["manager"].(string)
		e.operation, _ = m["operation"].(string)
		e.subresource, _ = m["subresource"].(string)
		if s, _ := m["time"].(string); s != "" {
			e.time, _ = time.Parse(time.RFC3339, s)
		}
		e.fields, _ = m["fieldsV1"].(map[string]any)
		out = append(out, e)
	}
	return out
}

// fieldKey is a path step in fieldsV1 notation: f:<key>, or k:{"name":"web"}
// for an element of a keyed list.
func fieldKey(s seg) string {
	if !s.elem {
		return "f:" + s.key
	}
	v, _ := json.Marshal(s.val)
	return `k:{"` + s.key + `":` + string(v) + `}`
}

// depth is how far path reaches into a manager's field set: len(path)
// when the manager owns the field (or a field above it, an empty set
// meaning the whole subtree), less for a partial match.
func depth(fields map[string]any, path []seg) int {
	node := fields
	for i, s := range path {
		next, ok := node[fieldKey(s)].(map[string]any)
		if !ok {
			return i
		}
		if len(next) == 0 {
			return len(path) // owns everything below
		}
		node = next
	}
	return len(path)
}

// attribute picks the manager of the changed fields: the deepest match
// over any leaf (at least two steps, so owning some of "metadata" or
// "spec" isn't enough), the latest on ties.
func attribute(raw []any, leaves []leaf) (name, op string, at time.Time) {
	var best *manager
	bestDepth := 1
	ms := managersOf(raw)
	for i := range ms {
		m := &ms[i]
		d := 0
		for _, l := range leaves {
			d = max(d, depth(m.fields, l.path))
		}
		if d > bestDepth || d == bestDepth && best != nil && m.time.After(best.time) {
			best, bestDepth = m, d
		}
	}
	if best == nil {
		return "", "", time.Time{}
	}
	return best.name, best.operation, best.time
}

// creator is the manager that created the object: the earliest entry
// that isn't a subresource's.
func creator(raw []any) (name, op string, at time.Time) {
	var best *manager
	ms := managersOf(raw)
	for i := range ms {
		m := &ms[i]
		if m.subresource != "" {
			continue
		}
		if best == nil || m.time.Before(best.time) {
			best = m
		}
	}
	if best == nil {
		return "", "", time.Time{}
	}
	return best.name, best.operation, best.time
}
