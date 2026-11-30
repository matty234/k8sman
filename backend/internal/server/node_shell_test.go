package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestNodeShell(t *testing.T) {
	p := nodeShellPod("worker-1", "default", "busybox:1.37")
	sp := p.Spec
	if !strings.HasPrefix(p.Name, "node-debugger-worker-1-") || len(p.Name) != len("node-debugger-worker-1-")+5 ||
		p.Labels["app.kubernetes.io/managed-by"] != "k8sman" || p.Labels["k8sman.dev/node-debug"] != "worker-1" ||
		sp.NodeName != "worker-1" || !sp.HostPID || !sp.HostNetwork || !sp.HostIPC ||
		sp.RestartPolicy != corev1.RestartPolicyNever || sp.ActiveDeadlineSeconds == nil ||
		len(sp.Tolerations) != 1 || sp.Tolerations[0].Operator != corev1.TolerationOpExists ||
		!*sp.Containers[0].SecurityContext.Privileged || sp.Containers[0].VolumeMounts[0].MountPath != "/host" ||
		sp.Volumes[0].HostPath.Path != "/" {
		t.Fatalf("unexpected pod: %+v", p)
	}

	// Refused on a read-only context, before touching the cluster.
	s := &Server{mux: http.NewServeMux(), readOnly: true}
	s.nodeShellRoutes()
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/node-shell", strings.NewReader(`{"node":"worker-1"}`)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("read-only: %d %s", w.Code, w.Body)
	}
}
