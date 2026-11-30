package loki

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/matty234/k8sman/backend/internal/ttlcache"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

var (
	discoveryCacheTTL  = 30 * time.Second
	failedDiscoveryTTL = 10 * time.Second
)

// Status is the GET /api/loki/status payload.
type Status struct {
	// Found is true when a Loki endpoint was found (or configured); it may
	// still be unreachable (see Instance.Reachable / Error).
	Found    bool      `json:"found"`
	Instance *Instance `json:"instance,omitempty"`
	// Others lists the IDs of other candidates that were not chosen.
	Others    []string  `json:"others,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
	// Error is set when discovery itself failed (e.g. RBAC forbids listing
	// Services).
	Error string `json:"error,omitempty"`
}

// env is everything discovery and requests need from the active context.
type env struct {
	key      string // cache key: the kube context plus its settings
	typed    kubernetes.Interface
	req      requester
	settings Settings
}

type discoverer struct {
	cache ttlcache.Cache[string, *Status]
}

func newDiscoverer() *discoverer {
	return &discoverer{cache: ttlcache.Cache[string, *Status]{OK: discoveryCacheTTL, Fail: failedDiscoveryTTL, Timeout: 12 * time.Second}}
}

func (d *discoverer) get(ctx context.Context, e env, refresh bool) *Status {
	s, err := d.cache.Get(ctx, e.key, refresh, func(ctx context.Context) (*Status, bool) {
		s := discover(ctx, e)
		return s, s.Found && s.Instance.Reachable
	})
	if err != nil {
		return &Status{CheckedAt: time.Now().UTC(), Error: err.Error()}
	}
	return s
}

// Service-name conventions. A Service is a candidate when "loki" is one of
// the dash-separated parts of its name (loki, loki-gateway,
// <release>-loki-read, loki-distributed-query-frontend) or its
// app.kubernetes.io/name label says loki, and no part names an internal
// component that can't answer queries on its own.
var notQueryable = map[string]bool{
	"headless": true, "memberlist": true, "gossip": true, "ingester": true, "distributor": true, "querier": true,
	"compactor": true, "ruler": true, "backend": true, "write": true, "canary": true, "cache": true,
	"memcached": true, "chunks": true, "results": true, "index": true, "scheduler": true, "pattern": true,
}

// Component ranks: lower is preferred.
const (
	rankGateway = iota
	rankFrontend
	rankRead
	rankSingle
)

var componentNames = [...]string{"gateway", "query-frontend", "read", "single"}

// classify says whether svc looks like a Loki query endpoint, and which.
func classify(svc *corev1.Service) (rank int, ok bool) {
	if svc.Spec.ClusterIP == corev1.ClusterIPNone {
		return 0, false
	}
	parts := strings.Split(svc.Name, "-")
	for _, p := range parts {
		if notQueryable[p] {
			return 0, false
		}
	}
	l := svc.Labels
	name := l["app.kubernetes.io/name"]
	if !slices.Contains(parts, "loki") && name != "loki" && name != "loki-distributed" {
		return 0, false
	}
	comp := l["app.kubernetes.io/component"]
	switch {
	case slices.Contains(parts, "gateway") || comp == "gateway":
		return rankGateway, true
	case strings.Contains(svc.Name, "query-frontend") || comp == "query-frontend":
		return rankFrontend, true
	case slices.Contains(parts, "read") || comp == "read":
		return rankRead, true
	case comp == "" || comp == "single-binary":
		return rankSingle, true
	}
	return 0, false
}

// queryPort picks the HTTP port of a Loki Service: the gateway serves on 80,
// everything else on 3100; else a port named like HTTP.
func queryPort(svc *corev1.Service, rank int) string {
	order := []int32{3100, 80}
	if rank == rankGateway {
		order = []int32{80, 3100}
	}
	usable := func(p corev1.ServicePort) bool {
		n := strings.ToLower(p.Name)
		return (p.Protocol == "" || p.Protocol == corev1.ProtocolTCP) && !strings.Contains(n, "grpc") && !strings.Contains(n, "gossip") && p.Port != 9095 && p.Port != 7946
	}
	for _, want := range order {
		for _, p := range svc.Spec.Ports {
			if p.Port == want && usable(p) {
				return strconv.Itoa(int(p.Port))
			}
		}
	}
	for _, p := range svc.Spec.Ports {
		if usable(p) && (strings.HasPrefix(strings.ToLower(p.Name), "http") || p.Name == "web") {
			return strconv.Itoa(int(p.Port))
		}
	}
	return ""
}

// candidates lists the Loki query endpoints among services, best first.
func candidates(services []corev1.Service) []*Instance {
	type ranked struct {
		in   *Instance
		rank int
	}
	var out []ranked
	for i := range services {
		svc := &services[i]
		rank, ok := classify(svc)
		if !ok {
			continue
		}
		port := queryPort(svc, rank)
		if port == "" {
			continue
		}
		scheme := "http"
		if port == "443" {
			scheme = "https"
		}
		out = append(out, ranked{&Instance{
			ID: svc.Namespace + "/" + svc.Name, Namespace: svc.Namespace, Service: svc.Name, Port: port,
			Scheme: scheme, Source: "service", Component: componentNames[rank],
		}, rank})
	}
	pref := func(ns string) int { // the usual homes first
		switch ns {
		case "loki", "monitoring", "logging", "observability":
			return 0
		}
		return 1
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if pa, pb := pref(a.in.Namespace), pref(b.in.Namespace); pa != pb {
			return pa < pb
		}
		return a.in.ID < b.in.ID
	})
	res := make([]*Instance, len(out))
	for i, r := range out {
		res[i] = r.in
	}
	return res
}

// discover finds the Loki to use: the manual override when set, else the
// best reachable candidate Service (gateway, then query-frontend, read
// path, single binary), else the best unreachable one.
func discover(ctx context.Context, e env) *Status {
	s := &Status{CheckedAt: time.Now().UTC()}
	var list []*Instance
	if e.settings.manual() {
		list = []*Instance{e.settings.instance()}
	} else {
		services, err := e.typed.CoreV1().Services("").List(ctx, metav1.ListOptions{ResourceVersion: "0"})
		if err != nil {
			s.Error = err.Error()
			return s
		}
		list = candidates(services.Items)
		if len(list) > 6 {
			list = list[:6]
		}
	}
	var wg sync.WaitGroup
	for _, in := range list {
		in.Tenant = e.settings.Tenant
		wg.Add(1)
		go func() {
			defer wg.Done()
			probe(ctx, e.req, in, e.settings.Labels)
		}()
	}
	wg.Wait()
	// list is in preference order: take the first that answers.
	best := slices.IndexFunc(list, func(in *Instance) bool { return in.Reachable })
	if best < 0 && len(list) > 0 {
		best = 0
	}
	if best >= 0 {
		s.Found, s.Instance = true, list[best]
		for i, in := range list {
			if i != best {
				s.Others = append(s.Others, in.ID)
			}
		}
	}
	return s
}

// probe checks that in answers and works out its label mapping from the
// label names Loki knows about.
func probe(ctx context.Context, r requester, in *Instance, override *LabelMap) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var names []string
	err := getData(ctx, r, in, "/loki/api/v1/labels", url.Values{"since": {"24h"}}, &names)
	in.Reachable = err == nil
	if err != nil {
		in.Error = err.Error()
	}
	in.Labels, in.LabelsFrom = DetectLabels(names)
	if override != nil {
		in.Labels, in.LabelsFrom = override.over(in.Labels, in.LabelsFrom)
	}
}

// over returns base with the non-empty fields of o replacing it.
func (o LabelMap) over(base LabelMap, from string) (LabelMap, string) {
	set := false
	for _, f := range []struct {
		dst *string
		v   string
	}{{&base.Namespace, o.Namespace}, {&base.Pod, o.Pod}, {&base.Container, o.Container}} {
		if f.v != "" {
			*f.dst, set = f.v, true
		}
	}
	if set {
		from = "settings"
	}
	return base, from
}

// Known shipper conventions: promtail, Grafana Alloy and k8s-monitoring use
// the first; OpenTelemetry (OTLP into Loki) the second.
var knownLabels = []LabelMap{
	{Namespace: "namespace", Pod: "pod", Container: "container"},
	{Namespace: "k8s_namespace_name", Pod: "k8s_pod_name", Container: "k8s_container_name"},
}

// DetectLabels picks the known label set the Loki's label names fit best
// (the first on a tie). from is "detected", or "default" when none of the
// names matched.
func DetectLabels(names []string) (m LabelMap, from string) {
	best, bestScore := knownLabels[0], 0
	for _, k := range knownLabels {
		score := 0
		for _, n := range []string{k.Namespace, k.Pod, k.Container} {
			if slices.Contains(names, n) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = k, score
		}
	}
	if bestScore == 0 {
		return best, "default"
	}
	return best, "detected"
}
