// Package history records what changed in the objects k8sman already
// watches, so the inspector can answer "what changed?" as well as "why is
// it broken?".
//
// The shared watch cache (internal/kcache) calls Store.Observe for every
// ADDED, MODIFIED and DELETED event of a stream it runs anyway; nothing here
// starts a watch. Each MODIFIED event is diffed against the cached previous
// version, noise is dropped (resourceVersion, managedFields, generation,
// heartbeats and other timestamps, condition messages, see ignored), and
// what is left is kept as a Change: a few summary lines, the changed
// fields' old and new values, and who made it (see attribute). Secret
// values are never kept, only which keys changed.
//
// Everything is in memory, per kube context, bounded (see Limits), and
// gone when the context changes or the app quits.
package history

import (
	"strconv"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Limits bound a store's memory.
type Limits struct {
	MaxEntries int // changes kept in all
	MaxBytes   int // their estimated size
	PerObject  int // changes kept per object
}

// DefaultLimits: about 16 MiB at most, typically far less (a change is a
// few hundred bytes).
var DefaultLimits = Limits{MaxEntries: 20000, MaxBytes: 16 << 20, PerObject: 100}

// Change is one recorded change of one object.
type Change struct {
	ID        uint64    `json:"id"`
	Time      time.Time `json:"time"`
	Type      string    `json:"type"` // Added, Modified or Deleted
	Group     string    `json:"group"`
	Version   string    `json:"version"`
	Resource  string    `json:"resource"`
	Kind      string    `json:"kind"`
	Namespace string    `json:"namespace,omitempty"`
	Name      string    `json:"name"`
	UID       string    `json:"uid,omitempty"`
	// ResourceVersion is the object's version after the change.
	ResourceVersion string `json:"resourceVersion,omitempty"`
	// Manager made the change, as managedFields say (see attribute);
	// "" when they don't tell (deletions, fields no manager owns).
	Manager   string     `json:"manager,omitempty"`
	Operation string     `json:"operation,omitempty"`
	ManagedAt *time.Time `json:"managedAt,omitempty"`
	Summary   []string   `json:"summary"`
	// Paths are the changed fields, e.g. spec.template.spec.containers[web].image.
	Paths []string `json:"paths,omitempty"`
	// Owner is the object's controller (kind/name in its namespace).
	Owner *Owner `json:"owner,omitempty"`
	// Before and After hold only the changed fields' values, for a diff.
	Before map[string]any `json:"-"`
	After  map[string]any `json:"-"`

	size int
	gone bool // evicted by the per-object cap; still in the queue
}

// Owner is an object's controller.
type Owner struct {
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// Ref names an object.
type Ref struct {
	Group, Kind, Namespace, Name string
}

func (r Ref) key() string { return r.Group + "/" + r.Kind + "/" + r.Namespace + "/" + r.Name }

type object struct {
	ref     Ref
	changes []*Change
	lastRV  string
	owner   *Owner
}

// Store holds the changes of one kube context.
type Store struct {
	limits Limits

	mu      sync.Mutex
	seq     uint64
	queue   []*Change // oldest first, from head
	head    int
	bytes   int
	objects map[string]*object
}

// NewStore makes an empty store.
func NewStore(l Limits) *Store {
	return &Store{limits: l, objects: map[string]*object{}}
}

// excluded are kinds whose changes are churn, not history: Events,
// Leases (leader election, node heartbeats) and endpoints (every pod
// readiness flip, already visible on the pods).
var excluded = map[schema.GroupResource]bool{
	{Resource: "events"}:                                        true,
	{Group: "events.k8s.io", Resource: "events"}:                true,
	{Group: "coordination.k8s.io", Resource: "leases"}:          true,
	{Resource: "endpoints"}:                                     true,
	{Group: "discovery.k8s.io", Resource: "endpointslices"}:     true,
	{Group: "metrics.k8s.io", Resource: "pods"}:                 true,
	{Group: "metrics.k8s.io", Resource: "nodes"}:                true,
	{Group: "coordination.k8s.io", Resource: "leasecandidates"}: true,
}

// Records reports whether changes of a resource are recorded at all.
func Records(gr schema.GroupResource) bool { return !excluded[gr] }

// Event is one watch event as the cache saw it.
type Event struct {
	Type     string // ADDED, MODIFIED, DELETED
	Resource schema.GroupVersionResource
	// Old is the cached previous version (nil for ADDED); New the event's
	// object. Both are as the cache keeps them (trimmed, or a lean
	// summary) and must not be modified.
	Old, New *unstructured.Unstructured
	// Managed is New's metadata.managedFields from before the cache
	// trimmed them.
	Managed []any
	Time    time.Time
}

// Observe records ev if it is a meaningful change. It is called on the
// watch's goroutine: cheap when nothing changed.
func (s *Store) Observe(ev Event) {
	if s == nil || ev.New == nil {
		return
	}
	u := ev.New
	ref := Ref{Group: ev.Resource.Group, Kind: u.GetKind(), Namespace: u.GetNamespace(), Name: u.GetName()}
	rv := u.GetResourceVersion()
	s.mu.Lock()
	o := s.objects[ref.key()]
	dup := o != nil && rv != "" && !newer(rv, o.lastRV)
	s.mu.Unlock()
	if dup {
		return // another stream of the kind saw it first
	}
	c := &Change{
		Group: ev.Resource.Group, Version: ev.Resource.Version, Resource: ev.Resource.Resource,
		Kind: ref.Kind, Namespace: ref.Namespace, Name: ref.Name, UID: string(u.GetUID()), ResourceVersion: rv,
	}
	var at time.Time
	switch ev.Type {
	case "ADDED":
		c.Type, c.Summary = "Added", []string{"created"}
		c.Manager, c.Operation, at = creator(ev.Managed)
	case "DELETED":
		c.Type, c.Summary = "Deleted", []string{"deleted"}
	default:
		if ev.Old == nil {
			return
		}
		leaves, more := diff(ev.Old.Object, u.Object, ref.Kind == "Secret" && ref.Group == "")
		if len(leaves) == 0 {
			// Only noise changed; remember the version so another
			// stream's copy of the event is skipped too.
			s.mu.Lock()
			if o := s.objects[ref.key()]; o != nil && newer(rv, o.lastRV) {
				o.lastRV = rv
			}
			s.mu.Unlock()
			return
		}
		c.Type = "Modified"
		c.Summary = summarise(ref.Kind, leaves, more, ev.Old.Object, u.Object)
		c.Paths = make([]string, len(leaves))
		for i, l := range leaves {
			c.Paths[i] = l.String()
			leaves[i].old, leaves[i].new = clip(l.old), clip(l.new)
		}
		c.Before, c.After = partial(leaves, 0), partial(leaves, 1)
		c.Manager, c.Operation, at = attribute(ev.Managed, leaves)
	}
	if !at.IsZero() {
		c.ManagedAt = &at
	}
	if ow := controller(u); ow != nil {
		c.Owner = ow
	}
	c.Time = ev.Time
	if c.Time.IsZero() {
		c.Time = time.Now()
	}
	c.size = sizeOf(c)
	s.add(ref, c, rv)
}

// newer compares resourceVersions: numerically when both are numbers (as
// etcd's are), else any different version counts as newer.
func newer(rv, last string) bool {
	if last == "" {
		return true
	}
	a, err1 := strconv.ParseUint(rv, 10, 64)
	b, err2 := strconv.ParseUint(last, 10, 64)
	if err1 != nil || err2 != nil {
		return rv != last
	}
	return a > b
}

func controller(u *unstructured.Unstructured) *Owner {
	for _, o := range u.GetOwnerReferences() {
		if o.Controller != nil && *o.Controller {
			gv, _ := schema.ParseGroupVersion(o.APIVersion)
			return &Owner{Group: gv.Group, Kind: o.Kind, Name: o.Name}
		}
	}
	return nil
}

func sizeOf(c *Change) int {
	n := 400 + len(c.Name) + len(c.Namespace) + len(c.Kind) + len(c.Manager)
	for _, s := range c.Summary {
		n += len(s) + 16
	}
	for _, s := range c.Paths {
		n += len(s) + 16
	}
	return n + approxSize(c.Before, 1<<30) + approxSize(c.After, 1<<30)
}

func (s *Store) add(ref Ref, c *Change, rv string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objects[ref.key()]
	if o == nil {
		o = &object{ref: ref}
		s.objects[ref.key()] = o
	} else if rv != "" && !newer(rv, o.lastRV) {
		return // raced with another stream
	}
	s.seq++
	c.ID = s.seq
	if rv != "" {
		o.lastRV = rv
	}
	if c.Owner != nil {
		o.owner = c.Owner
	}
	o.changes = append(o.changes, c)
	s.queue = append(s.queue, c)
	s.bytes += c.size
	if len(o.changes) > s.limits.PerObject {
		old := o.changes[0]
		o.changes = o.changes[1:]
		old.gone = true // its memory goes when the queue reaches it
	}
	for s.live() > s.limits.MaxEntries || s.bytes > s.limits.MaxBytes {
		s.evictOldest()
	}
	// Compact the queue once the dead head is half of it.
	if s.head > 1024 && s.head > len(s.queue)/2 {
		s.queue = append([]*Change(nil), s.queue[s.head:]...)
		s.head = 0
	}
}

func (s *Store) live() int { return len(s.queue) - s.head }

func (s *Store) evictOldest() {
	if s.head >= len(s.queue) {
		return
	}
	c := s.queue[s.head]
	s.queue[s.head] = nil
	s.head++
	s.bytes -= c.size
	if c.gone {
		return
	}
	k := Ref{c.Group, c.Kind, c.Namespace, c.Name}.key()
	if o := s.objects[k]; o != nil {
		if len(o.changes) > 0 && o.changes[0] == c {
			o.changes = o.changes[1:]
		}
		if len(o.changes) == 0 {
			delete(s.objects, k)
		}
	}
}

// Clear forgets everything (the context changed).
func (s *Store) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue, s.head, s.bytes = nil, 0, 0
	s.objects = map[string]*object{}
}

// Stats reports the changes kept and their estimated size in bytes.
func (s *Store) Stats() (entries, bytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, o := range s.objects {
		n += len(o.changes)
	}
	return n, s.bytes
}

// Object returns ref's changes, newest first.
func (s *Store) Object(ref Ref) []Change {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objects[ref.key()]
	if o == nil {
		return nil
	}
	out := make([]Change, 0, len(o.changes))
	for i := len(o.changes) - 1; i >= 0; i-- {
		out = append(out, *o.changes[i])
	}
	return out
}

// Owned lists the recorded objects in namespace ns whose controller is
// owner (kind and name).
func (s *Store) Owned(ns string, owner Owner) []Ref {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Ref
	for _, o := range s.objects {
		if o.ref.Namespace == ns && o.owner != nil && o.owner.Kind == owner.Kind && o.owner.Name == owner.Name && o.owner.Group == owner.Group {
			out = append(out, o.ref)
		}
	}
	return out
}

// Query selects changes for a feed.
type Query struct {
	// Namespaces limits to these namespaces (nil = all, cluster-scoped
	// objects included; a set leaves cluster-scoped objects out).
	Namespaces map[string]bool
	// Kinds limits to these "group/Kind" (nil = all).
	Kinds map[string]bool
	Since time.Time
	Limit int
}

// Feed returns matching changes, newest first.
func (s *Store) Feed(q Query) []Change {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Change
	for i := len(s.queue) - 1; i >= s.head; i-- {
		c := s.queue[i]
		if c.gone {
			continue
		}
		if !q.Since.IsZero() && c.Time.Before(q.Since) {
			break // the queue is in time order
		}
		if q.Namespaces != nil && !q.Namespaces[c.Namespace] {
			continue
		}
		if q.Kinds != nil && !q.Kinds[c.Group+"/"+c.Kind] {
			continue
		}
		out = append(out, *c)
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out
}
