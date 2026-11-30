package kcache

import (
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/history"
)

// Change history.
//
// Every stream feeds its events to the cache's history.Store: the store
// diffs each MODIFIED object against the version the stream had cached and
// keeps what meaningfully changed. Only streams that run anyway are
// recorded (nothing is started for history), from the moment a stream
// first synced (stream.since); a re-list after an expired watch records the
// net change of each object since the last version seen.
//
// Recording runs on the stream's goroutine after its lock is released, so
// subscribers aren't held up by it.

// activeHist is the cache whose context the app shows; only it records,
// and switching context clears the others (ActivateHistory). nil until
// the first switch: then every cache records (there is one).
var activeHist atomic.Pointer[Cache]

// ActivateHistory makes c's context the one whose changes are recorded,
// and forgets what was recorded for every other context.
func ActivateHistory(c *cluster.Clients) {
	if c == nil {
		return
	}
	k := For(c)
	registryMu.Lock()
	for _, o := range registry {
		if o != k {
			o.hist.Clear()
		}
	}
	registryMu.Unlock()
	activeHist.Store(k)
}

// History is the change store of this cache's context.
func (c *Cache) History() *history.Store { return c.hist }

// recording reports whether the stream's events are recorded.
func (s *stream) recording() bool {
	if a := activeHist.Load(); a != nil && a != s.c {
		return false
	}
	return s.c.hist != nil && history.Records(s.key.GVR.GroupResource())
}

// managedFields is u's raw metadata.managedFields (shared, not copied).
func managedFields(u *unstructured.Unstructured) []any {
	md, _ := u.Object["metadata"].(map[string]any)
	l, _ := md["managedFields"].([]any)
	return l
}

func (s *stream) record(t watch.EventType, prev, u *unstructured.Unstructured, managed []any) {
	if Pending(u) || prev != nil && Pending(prev) {
		return // a stand-in: nothing to compare
	}
	if t != watch.Modified && s.selective(u) {
		// On a selector watch, ADDED and DELETED also mean "started or
		// stopped matching"; a broader stream records real ones.
		return
	}
	if t == watch.Modified && prev == nil {
		return
	}
	s.c.hist.Observe(history.Event{Type: string(t), Resource: s.key.GVR, Old: prev, New: u, Managed: managed, Time: time.Now()})
}

// relist records a re-list: what changed between the cached items and the
// fresh list.
type relist struct {
	old     map[string]*unstructured.Unstructured
	managed map[string][]any
}

// startRelist prepares to record a re-list, or returns nil for a stream's
// first LIST (nothing to compare with).
func (s *stream) startRelist(list *unstructured.UnstructuredList) *relist {
	s.mu.Lock()
	first := s.since.IsZero()
	s.mu.Unlock()
	if first {
		return nil
	}
	rl := &relist{managed: make(map[string][]any, len(list.Items))}
	for i := range list.Items {
		u := &list.Items[i]
		rl.managed[objKey(u)] = managedFields(u)
	}
	return rl
}

// selective reports whether objects like u can enter or leave the stream
// without being created or deleted: a label selector, or a field selector
// other than u's own name.
func (s *stream) selective(u *unstructured.Unstructured) bool {
	return s.key.LabelSelector != "" || s.key.FieldSelector != "" && !onlyName(s.key.FieldSelector, u.GetName())
}

func (rl *relist) finish(s *stream, list *unstructured.UnstructuredList) {
	seen := make(map[string]bool, len(list.Items))
	for i := range list.Items {
		u := &list.Items[i]
		k := objKey(u)
		seen[k] = true
		prev := rl.old[k]
		switch {
		case prev == nil:
			s.record(watch.Added, nil, u, rl.managed[k])
		case prev.GetResourceVersion() != u.GetResourceVersion():
			s.record(watch.Modified, prev, u, rl.managed[k])
		}
	}
	for k, u := range rl.old {
		if !seen[k] {
			s.record(watch.Deleted, nil, u, nil)
		}
	}
}

// ---- coverage -------------------------------------------------------------

// Recording is a stream whose changes are being recorded.
type Recording struct {
	Group     string    `json:"group"`
	Resource  string    `json:"resource"`
	Namespace string    `json:"namespace,omitempty"` // "" = all namespaces
	Since     time.Time `json:"since"`
}

// RecordingSince is when recording of the object (group, resource,
// namespace, name) started: the earliest synced stream that sees it
// (all namespaces or its namespace, no label selector, any field selector
// only on its name). false when none does now.
func (c *Cache) RecordingSince(gr schema.GroupResource, ns, name string) (time.Time, bool) {
	var since time.Time
	for _, r := range c.recordings(func(k Key) bool {
		if k.GVR.GroupResource() != gr || k.LabelSelector != "" || k.Namespace != "" && k.Namespace != ns {
			return false
		}
		return k.FieldSelector == "" || onlyName(k.FieldSelector, name)
	}) {
		if since.IsZero() || r.Since.Before(since) {
			since = r.Since
		}
	}
	return since, !since.IsZero()
}

// Recordings lists the streams without selectors being recorded (one per
// resource and namespace scope, earliest first), for the Changes feed.
func (c *Cache) Recordings() []Recording {
	out := c.recordings(func(k Key) bool { return k.LabelSelector == "" && k.FieldSelector == "" })
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}

func (c *Cache) recordings(match func(Key) bool) []Recording {
	if a := activeHist.Load(); a != nil && a != c {
		return nil
	}
	c.mu.Lock()
	var ss []*stream
	for k, s := range c.streams {
		if history.Records(k.GVR.GroupResource()) && match(k) {
			ss = append(ss, s)
		}
	}
	c.mu.Unlock()
	seen := map[Recording]bool{}
	var out []Recording
	for _, s := range ss {
		s.mu.Lock()
		synced, since := s.synced, s.since
		s.mu.Unlock()
		if !synced || since.IsZero() {
			continue
		}
		r := Recording{Group: s.key.GVR.Group, Resource: s.key.GVR.Resource, Namespace: s.key.Namespace, Since: since}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// onlyName reports whether a field selector selects just metadata.name=name
// (optionally with its namespace).
func onlyName(sel, name string) bool {
	fs, err := fields.ParseSelector(sel)
	if err != nil {
		return false
	}
	ok := false
	for _, r := range fs.Requirements() {
		switch {
		case r.Field == "metadata.name" && (r.Operator == "=" || r.Operator == "==") && r.Value == name:
			ok = true
		case r.Field == "metadata.namespace":
		default:
			return false
		}
	}
	return ok && !strings.Contains(sel, "!")
}
