// Package loki reads logs from a Grafana Loki running in the cluster.
//
// Loki is found through Services (gateway, query-frontend, read path or a
// single binary) or a per-context manual override, and reached through the
// Kubernetes API server's service proxy, like internal/prom:
//
//	/api/v1/namespaces/<ns>/services/<scheme>:<svc>:<port>/proxy/<prefix>/loki/api/v1/...
//
// Only GET requests are made, so it is available on read-only contexts.
// Log lines are never logged or cached. See docs/FEATURES.md ("Logs from
// Loki") for the endpoints served under /api/loki.
package loki

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/matty234/k8sman/backend/internal/svcproxy"
	"k8s.io/client-go/rest"
)

const (
	probeTimeout = 4 * time.Second
	queryTimeout = 45 * time.Second
)

// Instance is the Loki query endpoint k8sman uses.
type Instance struct {
	// ID is "<namespace>/<service>".
	ID        string `json:"id"`
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      string `json:"port"`
	Scheme    string `json:"scheme"`
	// PathPrefix is where the API is served ("" = root).
	PathPrefix string `json:"pathPrefix,omitempty"`
	// Tenant is sent as X-Scope-OrgID when set.
	Tenant string `json:"tenant,omitempty"`
	// Source is "service" (discovered) or "settings" (manual override).
	Source string `json:"source"`
	// Component is what discovery took the Service for: gateway,
	// query-frontend, read or single.
	Component string `json:"component,omitempty"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
	// Labels maps the namespace, pod and container concepts to the
	// stream labels this Loki uses; LabelsFrom says how that was decided:
	// "settings", "detected" or "default".
	Labels     LabelMap `json:"labels"`
	LabelsFrom string   `json:"labelsFrom,omitempty"`
}

// ProxyPath is the API server path that reaches p on the instance.
func (in *Instance) ProxyPath(p string) string {
	scheme := cmp.Or(in.Scheme, "http")
	full := path.Join("/", in.PathPrefix, p)
	return fmt.Sprintf("/api/v1/namespaces/%s/services/%s:%s:%s/proxy%s", in.Namespace, scheme, in.Service, in.Port, full)
}

// UpstreamError is a non-2xx answer from Loki (or from the API server proxy
// in front of it).
type UpstreamError struct {
	Status     int
	Message    string
	NoInstance bool
}

func (e *UpstreamError) Error() string {
	if e.Status == 0 || e.NoInstance {
		return e.Message
	}
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
}

// requester performs one proxied GET. An interface so tests can point it
// at an httptest server.
type requester interface {
	get(ctx context.Context, in *Instance, p string, q url.Values) ([]byte, error)
}

type restRequester struct{ rc rest.Interface }

func (r restRequester) get(ctx context.Context, in *Instance, p string, q url.Values) ([]byte, error) {
	var header map[string]string
	if in.Tenant != "" {
		header = map[string]string{"X-Scope-OrgID": in.Tenant}
	}
	raw, code, err := svcproxy.Do(ctx, r.rc, "GET", in.ProxyPath(p), q, header, nil)
	if err == nil {
		return raw, nil
	}
	if svcproxy.TimedOut(ctx, err) {
		return nil, &UpstreamError{Status: 504, Message: fmt.Sprintf("loki %s timed out", in.ID)}
	}
	return nil, upstreamErr(code, raw, err)
}

// upstreamErr picks the most useful message from a failed response: Loki
// answers errors as plain text; the API server answers a Status.
func upstreamErr(code int, raw []byte, err error) error {
	code = svcproxy.StatusCode(code, err)
	msg := svcproxy.PlainText(raw)
	if msg == "" {
		var j struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &j) == nil {
			msg = cmp.Or(j.Error, j.Message)
		}
	}
	if msg == "" {
		if body, ok := svcproxy.UnexpectedResponse(err); ok {
			return upstreamErr(code, []byte(body), nil)
		}
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return &UpstreamError{Status: code, Message: cmp.Or(msg, "request failed")}
}

// envelope is Loki's {"status": "success", "data": ...} wrapper.
type envelope struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
}

func getData(ctx context.Context, r requester, in *Instance, p string, q url.Values, out any) error {
	raw, err := r.get(ctx, in, p, q)
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return &UpstreamError{Status: 502, Message: "not a Loki answer: " + err.Error()}
	}
	if env.Status != "success" {
		return &UpstreamError{Status: 502, Message: "loki returned status " + env.Status}
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return &UpstreamError{Status: 502, Message: "decode loki response: " + err.Error()}
	}
	return nil
}

func trimPrefix(p string) string {
	if p = strings.Trim(p, "/"); p != "" {
		return "/" + p
	}
	return ""
}
