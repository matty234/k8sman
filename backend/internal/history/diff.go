package history

import (
	"fmt"
	"sort"
	"strings"
)

// seg is one step of a field path: a map key, or (elem) the element of a
// keyed list whose field key has value val, e.g. containers[name=web].
type seg struct {
	key  string
	val  string
	elem bool
}

// leaf is one changed field: old or new is nil when the field was added
// or removed.
type leaf struct {
	path     []seg
	old, new any
}

func (l leaf) String() string { return pathString(l.path) }

func pathString(p []seg) string {
	var b strings.Builder
	for _, s := range p {
		if s.elem {
			b.WriteString("[" + s.val + "]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(s.key)
	}
	return b.String()
}

const (
	// maxLeaves bounds the fields one change records; the rest is counted.
	maxLeaves = 64
	// maxValue is the largest value (estimated JSON bytes) a leaf keeps;
	// bigger ones are replaced by a note.
	maxValue = 2048
	// maxString clips long strings kept in a leaf.
	maxString = 512
)

// differ walks two versions of an object and collects the changed fields,
// skipping the noise (see ignored).
type differ struct {
	secret bool // a Secret: values are compared, never kept
	leaves []leaf
	more   int // changed fields past maxLeaves
}

func (d *differ) add(path []seg, a, b any) {
	if len(d.leaves) >= maxLeaves {
		d.more++
		return
	}
	d.leaves = append(d.leaves, leaf{path: append([]seg(nil), path...), old: a, new: b})
}

// with is path plus s. The walk is depth first and add copies what it
// keeps, so siblings may reuse one backing array (no allocation per field).
func with(path []seg, s seg) []seg {
	return append(path, s)
}

func (d *differ) walk(path []seg, a, b any) {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			d.add(path, a, b)
			return
		}
		if d.secret && isSecretData(path) {
			d.secretData(path, av, bv)
			return
		}
		for k, x := range av {
			if ignored(path, k) {
				continue
			}
			if y, ok := bv[k]; ok {
				d.walk(with(path, seg{key: k}), x, y)
			} else {
				d.gone(path, k, x, nil)
			}
		}
		for k, y := range bv {
			if _, ok := av[k]; !ok && !ignored(path, k) {
				d.gone(path, k, nil, y)
			}
		}
	case []any:
		bv, ok := b.([]any)
		if !ok {
			d.add(path, a, b)
			return
		}
		if field := listKey(av, bv); field != "" {
			d.keyedList(path, field, av, bv)
			return
		}
		if !d.same(path, av, bv) {
			d.add(path, a, b)
		}
	default:
		if _, isMap := b.(map[string]any); isMap {
			d.add(path, a, b)
			return
		}
		if _, isList := b.([]any); isList {
			d.add(path, a, b)
			return
		}
		if a != b {
			d.add(path, a, b)
		}
	}
}

// gone records field k of path added (a nil) or removed (b nil). A
// Secret's whole data map coming or going is still compared key by key,
// so its values are never kept.
func (d *differ) gone(path []seg, k string, a, b any) {
	p := with(path, seg{key: k})
	if d.secret && isSecretData(p) {
		am, _ := a.(map[string]any)
		bm, _ := b.(map[string]any)
		d.secretData(p, am, bm)
		return
	}
	d.add(p, a, b)
}

// same compares two unkeyed lists element by element with the same noise
// rules, so e.g. a list whose entries differ only in timestamps is equal.
func (d *differ) same(path []seg, a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	sub := &differ{secret: d.secret}
	for i := range a {
		sub.walk(path, a[i], b[i])
		if len(sub.leaves) > 0 {
			return false
		}
	}
	return true
}

func (d *differ) keyedList(path []seg, field string, a, b []any) {
	for _, x := range a {
		e := x.(map[string]any)
		id := e[field].(string)
		p := with(path, seg{key: field, val: id, elem: true})
		if y := find(b, field, id); y != nil {
			d.walk(p, e, y)
		} else {
			d.add(p, e, nil)
		}
	}
	for _, y := range b {
		e := y.(map[string]any)
		if id := e[field].(string); find(a, field, id) == nil {
			d.add(with(path, seg{key: field, val: id, elem: true}), nil, e)
		}
	}
}

// find is the element of l whose field is id. Lists in objects are short
// (containers, conditions, ports), so a scan beats building an index.
func find(l []any, field, id string) map[string]any {
	for _, x := range l {
		if e := x.(map[string]any); e[field] == id {
			return e
		}
	}
	return nil
}

// listKey is the field that identifies the elements of both lists (name,
// or type for conditions), or "" when they aren't keyed that way.
func listKey(a, b []any) string {
	if len(a) == 0 && len(b) == 0 {
		return ""
	}
	for _, f := range []string{"name", "type"} {
		if keyedBy(a, f) && keyedBy(b, f) {
			return f
		}
	}
	return ""
}

func keyedBy(l []any, f string) bool {
	if len(l) > 64 {
		return false // long lists (node images, CR lists) are compared whole
	}
	for i, x := range l {
		m, ok := x.(map[string]any)
		if !ok {
			return false
		}
		s, ok := m[f].(string)
		if !ok {
			return false
		}
		for _, y := range l[:i] {
			if y.(map[string]any)[f] == s {
				return false // not unique: not a key
			}
		}
	}
	return true
}

// Secret values never leave the differ: only which keys were added,
// removed or changed. Values are compared as they are in the cache (the
// base64 data of a full object, or a lean summary's sizes).
const (
	hiddenOld = "(hidden: previous value)"
	hiddenNew = "(hidden: new value)"
	hidden    = "(hidden)"
)

func isSecretData(path []seg) bool {
	return len(path) == 1 && (path[0].key == "data" || path[0].key == "stringData")
}

func (d *differ) secretData(path []seg, a, b map[string]any) {
	for k, x := range a {
		if y, ok := b[k]; !ok {
			d.add(with(path, seg{key: k}), hidden, nil)
		} else if x != y {
			d.add(with(path, seg{key: k}), hiddenOld, hiddenNew)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			d.add(with(path, seg{key: k}), nil, hidden)
		}
	}
}

// ---- noise -------------------------------------------------------------

// volatileStatus are status fields that change without anything happening
// worth recording: heartbeats, timestamps, ids and live measurements.
var volatileStatus = map[string]bool{
	"lastProbeTime": true, "lastHeartbeatTime": true, "lastTransitionTime": true,
	"lastUpdateTime": true, "lastScaleTime": true, "startedAt": true, "finishedAt": true,
	"startTime": true, "completionTime": true, "lastScheduleTime": true, "lastSuccessfulTime": true,
	"containerID": true, "imageID": true, "observedGeneration": true,
	"currentMetrics": true,                     // HPA: changes every sync
	"images":         true,                     // Node: image GC
	"reconciledAt":   true, "observedAt": true, // Argo CD
	"heartbeatTime": true, "renewTime": true,
}

// noisyAnnotations change on their own, or (last-applied) copy the object,
// Secret values included.
var noisyAnnotations = map[string]bool{
	"kubectl.kubernetes.io/last-applied-configuration": true,
	"control-plane.alpha.kubernetes.io/leader":         true,
}

// ignored reports whether field k of the map at path is noise.
func ignored(path []seg, k string) bool {
	if len(path) == 0 {
		return false
	}
	top := path[0].key
	switch {
	case len(path) == 1 && top == "metadata":
		switch k {
		case "resourceVersion", "managedFields", "generation", "selfLink", "creationTimestamp", "uid":
			return true
		}
	case len(path) == 2 && top == "metadata" && path[1].key == "annotations":
		return noisyAnnotations[k]
	case top == "status":
		if volatileStatus[k] {
			return true
		}
		// A condition's message rewords itself (counts, names); its
		// status and reason are what matter.
		if k == "message" && path[len(path)-1].elem && len(path) >= 2 && path[len(path)-2].key == "conditions" {
			return true
		}
	}
	return false
}

// ---- values ------------------------------------------------------------

// clip copies v for keeping: long strings are cut and large values
// replaced by a note, so one change can't hold much memory.
func clip(v any) any {
	if v == nil {
		return nil
	}
	if n := approxSize(v, maxValue+1); n > maxValue {
		return fmt.Sprintf("(%d bytes, not kept)", n)
	}
	return copyValue(v)
}

func copyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, y := range x {
			m[k] = copyValue(y)
		}
		return m
	case []any:
		l := make([]any, len(x))
		for i, y := range x {
			l[i] = copyValue(y)
		}
		return l
	case string:
		if len(x) > maxString {
			return x[:maxString] + "…"
		}
		return x
	default:
		return x
	}
}

// approxSize estimates v's JSON size, stopping early once past limit.
func approxSize(v any, limit int) int {
	switch x := v.(type) {
	case map[string]any:
		n := 2
		for k, y := range x {
			n += len(k) + 4 + approxSize(y, limit-n)
			if n > limit {
				return n
			}
		}
		return n
	case []any:
		n := 2
		for _, y := range x {
			n += 1 + approxSize(y, limit-n)
			if n > limit {
				return n
			}
		}
		return n
	case string:
		return len(x) + 2
	default:
		return 8
	}
}

// partial builds the object made of just the changed fields' old (side 0)
// or new (side 1) values, for a YAML diff.
func partial(leaves []leaf, side int) map[string]any {
	root := map[string]any{}
	for _, l := range leaves {
		v := l.old
		if side == 1 {
			v = l.new
		}
		if v == nil {
			continue
		}
		insert(root, l.path, v)
	}
	return root
}

func insert(node map[string]any, path []seg, v any) {
	s := path[0]
	if len(path) == 1 {
		node[s.key] = v
		return
	}
	if next := path[1]; next.elem {
		list, _ := node[s.key].([]any)
		var el map[string]any
		for _, x := range list {
			if m, _ := x.(map[string]any); m != nil && m[next.key] == next.val {
				el = m
			}
		}
		if el == nil {
			el = map[string]any{next.key: next.val}
			node[s.key] = append(list, el)
		}
		if len(path) == 2 {
			if m, ok := v.(map[string]any); ok {
				for k, x := range m {
					el[k] = x
				}
			} else {
				el["value"] = v
			}
			return
		}
		insert(el, path[2:], v)
		return
	}
	child, _ := node[s.key].(map[string]any)
	if child == nil {
		child = map[string]any{}
		node[s.key] = child
	}
	insert(child, path[1:], v)
}

// diff returns the meaningful changed fields of an object, sorted by path.
func diff(old, cur map[string]any, secret bool) ([]leaf, int) {
	d := &differ{secret: secret}
	d.walk(make([]seg, 0, 16), old, cur)
	sort.Slice(d.leaves, func(i, j int) bool { return d.leaves[i].String() < d.leaves[j].String() })
	return d.leaves, d.more
}
