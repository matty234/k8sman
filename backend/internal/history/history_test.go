package history

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func obj(t *testing.T, s string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	if err := json.Unmarshal([]byte(s), &u.Object); err != nil {
		t.Fatal(err)
	}
	return u
}

// TestObserve: noise is not recorded, meaningful changes are summarised and
// attributed, and Secret values never reach the store.
func TestObserve(t *testing.T) {
	st := NewStore(DefaultLimits)
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	pod := func(rv, ready, reason, image, beat string) *unstructured.Unstructured {
		return obj(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-1","namespace":"shop","resourceVersion":"`+rv+`",
			"generation":`+rv+`,"labels":{"app":"web"}},
			"spec":{"containers":[{"name":"web","image":"`+image+`"}]},
			"status":{"phase":"Running","conditions":[{"type":"Ready","status":"`+ready+`","reason":"`+reason+`","lastTransitionTime":"`+beat+`","message":"m`+rv+`"}]}}`)
	}
	kubelet := []any{map[string]any{"manager": "kubelet", "operation": "Update", "subresource": "status", "time": "2026-01-01T00:00:00Z",
		"fieldsV1": map[string]any{"f:status": map[string]any{"f:conditions": map[string]any{`k:{"type":"Ready"}`: map[string]any{"f:status": map[string]any{}, "f:reason": map[string]any{}}}}}}}

	// Heartbeat-only: resourceVersion, generation, a transition time and a
	// condition message change. Nothing is recorded.
	st.Observe(Event{Type: "MODIFIED", Resource: pods, Old: pod("1", "True", "", "web:1.4", "t1"), New: pod("2", "True", "", "web:1.4", "t2")})
	if n, _ := st.Stats(); n != 0 {
		t.Fatalf("noise recorded: %d changes", n)
	}

	st.Observe(Event{Type: "MODIFIED", Resource: pods, Old: pod("2", "True", "", "web:1.4", "t2"), New: pod("3", "False", "CrashLoopBackOff", "web:1.5", "t3"), Managed: kubelet})
	got := st.Object(Ref{Kind: "Pod", Namespace: "shop", Name: "web-1"})
	if len(got) != 1 {
		t.Fatalf("want 1 change, got %d", len(got))
	}
	c := got[0]
	want := []string{"image web:1.4 → web:1.5", "Ready True → False (CrashLoopBackOff)"}
	if strings.Join(c.Summary, "|") != strings.Join(want, "|") {
		t.Errorf("summary = %q, want %q", c.Summary, want)
	}
	if c.Manager != "kubelet" {
		t.Errorf("manager = %q, want kubelet", c.Manager)
	}

	// A Secret: one value changed, one key added. Only key names are kept.
	secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	sec := func(rv, data string) *unstructured.Unstructured {
		return obj(t, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"shop","resourceVersion":"`+rv+`",
			"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"password\":\"`+rv+`c2VjcmV0\"}}"}},"data":`+data+`}`)
	}
	st.Observe(Event{Type: "MODIFIED", Resource: secrets, Old: sec("1", `{"password":"c2VjcmV0"}`), New: sec("2", `{"password":"aHVudGVyMg==","user":"YWRtaW4="}`)})
	got = st.Object(Ref{Kind: "Secret", Namespace: "shop", Name: "db"})
	if len(got) != 1 {
		t.Fatalf("want 1 secret change, got %d", len(got))
	}
	if s := strings.Join(got[0].Summary, "|"); s != "key password changed|key user added" {
		t.Errorf("secret summary = %q", s)
	}
	kept, _ := json.Marshal([]any{got[0], got[0].Before, got[0].After})
	for _, v := range []string{"c2VjcmV0", "aHVudGVyMg", "YWRtaW4", "last-applied"} {
		if strings.Contains(string(kept), v) {
			t.Errorf("secret value or last-applied kept: %s", kept)
		}
	}
}
