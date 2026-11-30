package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/matty234/k8sman/backend/internal/history"
	"github.com/matty234/k8sman/backend/internal/httpx"
	"github.com/matty234/k8sman/backend/internal/kcache"
)

// Change history: what changed in the objects k8sman watches (see
// internal/history and kcache/history.go). Read-only, from memory.

func (s *Server) historyRoutes() {
	s.mux.HandleFunc("GET /api/history", s.handleHistoryFeed)
	s.mux.HandleFunc("GET /api/history/object", s.handleHistoryObject)
}

const (
	historyFeedLimit   = 200
	historyFeedMax     = 1000
	historyObjectLimit = 300
)

// changeOut is a change with its diff as two YAML documents holding only
// the changed fields (before and after).
type changeOut struct {
	history.Change
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

func withDiff(c history.Change) changeOut {
	out := changeOut{Change: c}
	out.Before, out.After = yamlOf(c.Before), yamlOf(c.After)
	return out
}

func yamlOf(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	b, err := yaml.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

// handleHistoryObject: one object's changes, newest first. With
// children=true, a namespaced object's changes come with those of what it
// controls, two levels down (a Deployment's ReplicaSets and their Pods).
func (s *Server) handleHistoryObject(w http.ResponseWriter, r *http.Request) {
	c, rq, err := s.parseResource(r.Context(), r)
	if err != nil {
		writeErr(w, err)
		return
	}
	q := r.URL.Query()
	name := q.Get("name")
	if name == "" {
		writeErr(w, httpx.BadRequest("name is required"))
		return
	}
	kc := kcache.For(c)
	st := kc.History()
	ref := history.Ref{Group: rq.Type.Group, Kind: rq.Type.Kind, Namespace: rq.Namespace, Name: name}
	items := st.Object(ref)
	if b, _ := strconv.ParseBool(q.Get("children")); b && rq.Namespace != "" {
		for _, ch := range descendants(kc, ref) {
			items = append(items, st.Object(ch)...)
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	}
	if len(items) > historyObjectLimit {
		items = items[:historyObjectLimit]
	}
	out := make([]changeOut, len(items))
	for i, ch := range items {
		out[i] = withDiff(ch)
	}
	resp := map[string]any{"items": out, "recording": false}
	if since, ok := kc.RecordingSince(schema.GroupResource{Group: rq.Type.Group, Resource: rq.Type.Resource}, rq.Namespace, name); ok {
		resp["recording"], resp["since"] = true, since
	}
	httpx.WriteJSON(w, 200, resp)
}

// descendants are the objects ref controls, and what they control: from
// the recorded changes' owners and from every warm stream (a ReplicaSet
// that never changed still leads to its Pods).
func descendants(kc *kcache.Cache, ref history.Ref) []history.Ref {
	ns := ref.Namespace
	warm := map[history.Owner][]history.Ref{}
	for _, snap := range kc.Warm() {
		for _, u := range snap.Items {
			if u.GetNamespace() != ns {
				continue
			}
			for _, o := range u.GetOwnerReferences() {
				if o.Controller == nil || !*o.Controller {
					continue
				}
				og, _ := schema.ParseGroupVersion(o.APIVersion)
				ug, _ := schema.ParseGroupVersion(u.GetAPIVersion())
				k := history.Owner{Group: og.Group, Kind: o.Kind, Name: o.Name}
				warm[k] = append(warm[k], history.Ref{Group: ug.Group, Kind: u.GetKind(), Namespace: ns, Name: u.GetName()})
			}
		}
	}
	seen := map[history.Ref]bool{ref: true}
	var out []history.Ref
	level := []history.Ref{ref}
	for depth := 0; depth < 2; depth++ {
		var next []history.Ref
		for _, p := range level {
			o := history.Owner{Group: p.Group, Kind: p.Kind, Name: p.Name}
			for _, ch := range append(kc.History().Owned(ns, o), warm[o]...) {
				if !seen[ch] {
					seen[ch] = true
					next = append(next, ch)
				}
			}
		}
		out = append(out, next...)
		level = next
	}
	return out
}

// handleHistoryFeed: recent changes across the cluster or a namespace
// scope, newest first. kinds=group/Kind,… (core kinds as /Pod), since
// (RFC3339), limit (default 200, at most 1000).
func (s *Server) handleHistoryFeed(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope, err := s.parseScope(q)
	if err != nil {
		writeErr(w, httpx.BadRequest("%v", err))
		return
	}
	hq := history.Query{Limit: historyFeedLimit}
	if !scope.All() {
		hq.Namespaces = map[string]bool{}
		for _, ns := range scope {
			hq.Namespaces[ns] = true
		}
	}
	if k := q.Get("kinds"); k != "" {
		hq.Kinds = map[string]bool{}
		for _, x := range strings.Split(k, ",") {
			if x = strings.TrimSpace(x); x != "" {
				if !strings.Contains(x, "/") {
					x = "/" + x
				}
				hq.Kinds[x] = true
			}
		}
	}
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeErr(w, httpx.BadRequest("since must be RFC3339: %v", err))
			return
		}
		hq.Since = t
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, httpx.BadRequest("limit must be a positive number"))
			return
		}
		hq.Limit = min(n, historyFeedMax)
	}
	kc := kcache.For(s.mgr.Clients())
	items := kc.History().Feed(hq)
	if items == nil {
		items = []history.Change{}
	}
	recs := kc.Recordings()
	if recs == nil {
		recs = []kcache.Recording{}
	}
	entries, bytes := kc.History().Stats()
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "recording": recs, "entries": entries, "bytes": bytes})
}
