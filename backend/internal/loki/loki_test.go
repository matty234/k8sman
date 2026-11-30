package loki

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// httpRequester sends the proxied GETs straight to a test server.
type httpRequester struct{ base string }

func (h httpRequester) get(ctx context.Context, in *Instance, p string, q url.Values) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", h.base+p+"?"+q.Encode(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, &UpstreamError{Status: resp.StatusCode, Message: string(b)}
	}
	return b, nil
}

// Selector escaping, label-set detection, and a query read back through a
// fake Loki (OpenTelemetry labels, two streams, newest lines kept).
func TestSelectorDetectAndRun(t *testing.T) {
	m := LabelMap{Namespace: "ns", Pod: "pod", Container: "c"}
	got, err := Selector(m, Query{Namespace: `a"b`, Pods: []string{"web-1", "web.2"}, Container: `x\y`})
	if err != nil || got != `{ns="a\"b",pod=~"web-1|web\\.2",c="x\\y"}` {
		t.Fatalf("selector = %s, %v", got, err)
	}
	if got, _ := Selector(m, Query{PodRegex: "web-[a-z0-9]+-[a-z0-9]+"}); got != `{ns=~".+",pod=~"web-[a-z0-9]+-[a-z0-9]+"}` {
		t.Errorf("regex selector = %s", got)
	}
	if _, err := Selector(m, Query{PodRegex: "("}); err == nil {
		t.Error("invalid podRegex accepted")
	}
	if l, from := DetectLabels([]string{"k8s_namespace_name", "k8s_pod_name", "service_name"}); l.Pod != "k8s_pod_name" || from != "detected" {
		t.Errorf("otel detect = %+v %s", l, from)
	}
	if l, from := DetectLabels([]string{"app"}); l.Pod != "pod" || from != "default" {
		t.Errorf("default detect = %+v %s", l, from)
	}

	var pages int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loki/api/v1/labels":
			_, _ = io.WriteString(w, `{"status":"success","data":["k8s_namespace_name","k8s_pod_name","k8s_container_name"]}`)
		case "/loki/api/v1/query_range":
			pages++
			if r.URL.Query().Get("query") != `{k8s_namespace_name="prod",k8s_pod_name="web-1"}` || r.URL.Query().Get("direction") != "backward" {
				t.Errorf("query = %v", r.URL.Query())
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"streams","result":[
				{"stream":{"k8s_namespace_name":"prod","k8s_pod_name":"web-1","k8s_container_name":"app"},"values":[["3000000000","c"],["1000000000","a"]]},
				{"stream":{"k8s_namespace_name":"prod","k8s_pod_name":"web-1","k8s_container_name":"side"},"values":[["2000000000","b"]]}]}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	r := httpRequester{srv.URL}
	in := &Instance{ID: "monitoring/loki-gateway"}
	probe(context.Background(), r, in, nil)
	if !in.Reachable || in.Labels.Pod != "k8s_pod_name" {
		t.Fatalf("probe = %+v", in)
	}
	q, err := ParseQuery(url.Values{"namespace": {"prod"}, "pods": {"web-1"}, "limit": {"2"}, "sinceSeconds": {"3600"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), r, in, q)
	if err != nil {
		t.Fatal(err)
	}
	// Limit 2 of 3 lines: the newest two (b, c), oldest first.
	if len(res.Lines) != 2 || res.Lines[0].Line != "b" || res.Lines[1].Line != "c" || res.Lines[1].Container != "app" || !res.Truncated || pages != 1 {
		t.Errorf("result = %+v (pages %d)", res, pages)
	}
}
