package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilrand "k8s.io/apimachinery/pkg/util/rand"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/httpx"
)

// Node shell: like `kubectl debug node/<n> -it --image=<img> --profile=sysadmin`.
// A privileged pod pinned to the node, with host PID/network/IPC and the
// node's root filesystem at /host. The UI then execs into it over /api/exec
// and deletes it when the tab closes.
//
//   POST   /api/node-shell                       {node, namespace, image, keep}
//   DELETE /api/node-shell?namespace=&name=

const (
	nodeShellImage     = "busybox:1.37"
	nodeShellNamespace = "default"
	nodeShellContainer = "shell"
	nodeShellLabel     = "k8sman.dev/node-debug"
	nodeShellDeadline  = 12 * 60 * 60 // seconds: safety net if cleanup never runs
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func (s *Server) nodeShellRoutes() {
	s.mux.HandleFunc("POST /api/node-shell", s.handleNodeShellCreate)
	s.mux.HandleFunc("DELETE /api/node-shell", s.handleNodeShellDelete)
}

// NodeShellRequest is the body of POST /api/node-shell.
type NodeShellRequest struct {
	Node      string `json:"node"`
	Namespace string `json:"namespace"`
	Image     string `json:"image"`
	// Keep lists the node-shell pods (namespace/name) open tabs still own.
	// Any other k8sman node-shell pod is deleted first.
	Keep []string `json:"keep"`
}

func ptrTo[T any](v T) *T { return &v }

// nodeShellPod builds the pod spec for a shell on node.
func nodeShellPod(node, namespace, image string) *corev1.Pod {
	base := node
	if len(base) > 200 {
		base = base[:200]
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("node-debugger-%s-%s", base, strings.ToLower(utilrand.String(5))),
			Namespace: namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "k8sman",
				nodeShellLabel:                 node,
			},
		},
		Spec: corev1.PodSpec{
			NodeName:              node,
			HostPID:               true,
			HostNetwork:           true,
			HostIPC:               true,
			RestartPolicy:         corev1.RestartPolicyNever,
			ActiveDeadlineSeconds: ptrTo[int64](nodeShellDeadline),
			Tolerations:           []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{{
				Name:            nodeShellContainer,
				Image:           image,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Stdin:           true, // keeps the image's default shell alive
				TTY:             true,
				SecurityContext: &corev1.SecurityContext{Privileged: ptrTo(true)},
				VolumeMounts:    []corev1.VolumeMount{{Name: "host-root", MountPath: "/host"}},
			}},
			Volumes: []corev1.Volume{{
				Name:         "host-root",
				VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}},
			}},
		},
	}
}

func (s *Server) handleNodeShellCreate(w http.ResponseWriter, r *http.Request) {
	if s.isReadOnly() {
		httpx.WriteError(w, http.StatusForbidden, "Forbidden", "node shells are disabled in read-only mode: "+s.readOnlyMessage())
		return
	}
	req, ok := httpx.DecodeJSON[NodeShellRequest](w, r, 0)
	if !ok {
		return
	}
	if req.Node == "" {
		writeErr(w, httpx.BadRequest("node is required"))
		return
	}
	if req.Namespace == "" {
		req.Namespace = nodeShellNamespace
	}
	if !dnsLabel.MatchString(req.Namespace) || len(req.Namespace) > 63 {
		writeErr(w, httpx.BadRequest("namespace %q is invalid", req.Namespace))
		return
	}
	if req.Image == "" {
		req.Image = nodeShellImage
	}
	if strings.ContainsAny(req.Image, " \t\n") {
		writeErr(w, httpx.BadRequest("image %q is invalid", req.Image))
		return
	}
	c := s.mgr.Clients()
	if c == nil {
		writeErr(w, s.mgr.Err())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	node, err := c.Typed.CoreV1().Nodes().Get(ctx, req.Node, metav1.GetOptions{})
	if err != nil {
		writeErr(w, err)
		return
	}
	if node.Labels["kubernetes.io/os"] == "windows" {
		writeErr(w, httpx.BadRequest("node %s runs Windows: node shells are Linux only", req.Node))
		return
	}

	cleaned := deleteLeftoverNodeShells(ctx, c, req.Keep)

	pod := nodeShellPod(req.Node, req.Namespace, req.Image)
	if _, err := c.Typed.CoreV1().Pods(req.Namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		writeErr(w, err)
		return
	}
	if err := waitNodeShellRunning(ctx, c, req.Namespace, pod.Name); err != nil {
		// Don't leave a stuck pod behind (the request context may be done).
		dctx, dcancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer dcancel()
		_ = c.Typed.CoreV1().Pods(req.Namespace).Delete(dctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: ptrTo[int64](0)})
		httpx.WriteError(w, http.StatusGatewayTimeout, "NodeShellNotRunning", err.Error())
		return
	}
	log.Printf("node shell %s/%s on %s (image %s)", req.Namespace, pod.Name, req.Node, req.Image)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"name": pod.Name, "namespace": req.Namespace, "container": nodeShellContainer,
		"node": req.Node, "image": req.Image, "cleaned": cleaned, "context": c.Context,
	})
}

// deleteLeftoverNodeShells removes k8sman node-shell pods (by label, in any
// namespace the user can list) that no open tab owns. Best effort.
func deleteLeftoverNodeShells(ctx context.Context, c *cluster.Clients, keep []string) int {
	owned := map[string]bool{}
	for _, k := range keep {
		owned[k] = true
	}
	list, err := c.Typed.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/managed-by=k8sman," + nodeShellLabel,
	})
	if err != nil {
		return 0
	}
	n := 0
	for _, p := range list.Items {
		if owned[p.Namespace+"/"+p.Name] {
			continue
		}
		if err := c.Typed.CoreV1().Pods(p.Namespace).Delete(ctx, p.Name, metav1.DeleteOptions{GracePeriodSeconds: ptrTo[int64](0)}); err == nil {
			n++
		}
	}
	return n
}

// waitNodeShellRunning waits for the pod's container to run, naming the
// reason when it can't (image pull, rejected by the kubelet, not scheduled).
func waitNodeShellRunning(ctx context.Context, c *cluster.Clients, ns, name string) error {
	last := "pending"
	for {
		p, err := c.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		switch p.Status.Phase {
		case corev1.PodFailed, corev1.PodSucceeded:
			return fmt.Errorf("node shell pod %s ended: %s %s", name, p.Status.Reason, p.Status.Message)
		}
		if len(p.Status.ContainerStatuses) > 0 {
			st := p.Status.ContainerStatuses[0]
			switch {
			case st.State.Running != nil:
				return nil
			case st.State.Terminated != nil:
				return fmt.Errorf("node shell container exited: %s (exit %d) %s", st.State.Terminated.Reason, st.State.Terminated.ExitCode, st.State.Terminated.Message)
			case st.State.Waiting != nil:
				if fatalWaitingReasons[st.State.Waiting.Reason] {
					return fmt.Errorf("node shell container: %s: %s", st.State.Waiting.Reason, st.State.Waiting.Message)
				}
				last = "waiting: " + st.State.Waiting.Reason
			}
		}
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
				last = "not scheduled: " + cond.Message
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("node shell pod %s did not start in time (%s)", name, last)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// handleNodeShellDelete deletes a node-shell pod (only one k8sman created).
func (s *Server) handleNodeShellDelete(w http.ResponseWriter, r *http.Request) {
	ns, name := r.URL.Query().Get("namespace"), r.URL.Query().Get("name")
	if ns == "" || name == "" {
		writeErr(w, httpx.BadRequest("namespace and name are required"))
		return
	}
	c := s.mgr.Clients()
	if c == nil {
		writeErr(w, s.mgr.Err())
		return
	}
	pods := c.Typed.CoreV1().Pods(ns)
	p, err := pods.Get(r.Context(), name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": false})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, ok := p.Labels[nodeShellLabel]; !ok || p.Labels["app.kubernetes.io/managed-by"] != "k8sman" {
		writeErr(w, httpx.BadRequest("pod %s/%s is not a k8sman node shell", ns, name))
		return
	}
	if err := pods.Delete(r.Context(), name, metav1.DeleteOptions{GracePeriodSeconds: ptrTo[int64](0)}); err != nil && !apierrors.IsNotFound(err) {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
