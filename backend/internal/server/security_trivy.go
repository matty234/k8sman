package server

import (
	"context"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/kapi"
	"github.com/matty234/k8sman/backend/internal/kube"
)

// TrivyConfig is the Trivy Operator's scan schedule and scope, read from its
// Deployment's environment (the chart puts most of it in the
// trivy-operator-config ConfigMap, through envFrom).
type TrivyConfig struct {
	Namespace  string `json:"namespace"`
	Deployment string `json:"deployment"`
	Version    string `json:"version,omitempty"`
	// ReportTTL is how long a report lives before the operator deletes it,
	// which rescans the workload ("" = not set: the operator's default).
	// Besides that, workloads are scanned when they're created or changed.
	ReportTTL          string `json:"reportTTL,omitempty"`
	ConcurrentScanJobs int    `json:"concurrentScanJobs,omitempty"`
	ScanJobTimeout     string `json:"scanJobTimeout,omitempty"`
	ScanJobRetryAfter  string `json:"scanJobRetryAfter,omitempty"`
	// Scanners lists the scanners the environment turns on or off, in a
	// fixed order; those it doesn't mention are left out.
	Scanners []TrivyScanner `json:"scanners"`
	// CurrentRevisionsOnly: only the current ReplicaSet of a Deployment is
	// scanned (nil = not set).
	CurrentRevisionsOnly *bool    `json:"currentRevisionsOnly,omitempty"`
	TargetNamespaces     []string `json:"targetNamespaces,omitempty"`
	ExcludeNamespaces    []string `json:"excludeNamespaces,omitempty"`
	TargetWorkloads      []string `json:"targetWorkloads,omitempty"`
	// Compliance lists the ClusterComplianceReports and their cron schedules.
	Compliance []TrivyCompliance `json:"compliance,omitempty"`
	// Error says what couldn't be read (a forbidden ConfigMap, say); the
	// fields above are then partial.
	Error string `json:"error,omitempty"`
}

type TrivyScanner struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type TrivyCompliance struct {
	Name string `json:"name"`
	Cron string `json:"cron"`
}

var trivyScanners = []struct{ env, name string }{
	{"OPERATOR_VULNERABILITY_SCANNER_ENABLED", "Vulnerabilities"},
	{"OPERATOR_CONFIG_AUDIT_SCANNER_ENABLED", "Config audit"},
	{"OPERATOR_EXPOSED_SECRET_SCANNER_ENABLED", "Exposed secrets"},
	{"OPERATOR_RBAC_ASSESSMENT_SCANNER_ENABLED", "RBAC"},
	{"OPERATOR_INFRA_ASSESSMENT_SCANNER_ENABLED", "Infra assessment"},
	{"OPERATOR_CLUSTER_COMPLIANCE_ENABLED", "Compliance"},
	{"OPERATOR_SBOM_GENERATION_ENABLED", "SBOM"},
}

// trivyConfig finds the operator's Deployment and reads its configuration.
// It returns nil when no Deployment is found.
func trivyConfig(ctx context.Context, c *cluster.Clients, complianceServed bool, trivyVersion string) *TrivyConfig {
	l, err := c.Typed.AppsV1().Deployments("").List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=trivy-operator"})
	if err != nil || len(l.Items) == 0 {
		return nil
	}
	dep := &l.Items[0]
	var errs []string
	cm := func(name string) map[string]string {
		m, err := c.Typed.CoreV1().ConfigMaps(dep.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			errs = append(errs, "ConfigMap "+name+": "+err.Error())
			return nil
		}
		return m.Data
	}
	cfg := trivyConfigFrom(dep, cm)
	if complianceServed {
		if cl, err := c.Dynamic.Resource(kapi.Trivy.GVR(trivyVersion, "clustercompliancereports")).List(ctx, metav1.ListOptions{}); err == nil {
			for _, r := range cl.Items {
				cfg.Compliance = append(cfg.Compliance, TrivyCompliance{Name: r.GetName(), Cron: kube.Str(r.Object, "spec", "cron")})
			}
		}
	}
	cfg.Error = strings.Join(errs, "; ")
	return cfg
}

// trivyConfigFrom reads dep's operator container environment, resolving
// envFrom and configMapKeyRef through cm (nil for one it can't read).
func trivyConfigFrom(dep *appsv1.Deployment, cm func(name string) map[string]string) *TrivyConfig {
	cfg := &TrivyConfig{Namespace: dep.Namespace, Deployment: dep.Name, Version: dep.Labels["app.kubernetes.io/version"], Scanners: []TrivyScanner{}}
	cs := dep.Spec.Template.Spec.Containers
	if len(cs) == 0 {
		return cfg
	}
	ct := cs[0]
	for _, x := range cs {
		if x.Name == "trivy-operator" {
			ct = x
		}
	}
	cms := map[string]map[string]string{}
	get := func(name string) map[string]string {
		if m, ok := cms[name]; ok {
			return m
		}
		cms[name] = cm(name)
		return cms[name]
	}
	env := map[string]string{}
	for _, f := range ct.EnvFrom {
		if f.ConfigMapRef != nil {
			for k, v := range get(f.ConfigMapRef.Name) {
				env[f.Prefix+k] = v
			}
		}
	}
	for _, e := range ct.Env {
		switch {
		case e.ValueFrom == nil:
			env[e.Name] = e.Value
		case e.ValueFrom.ConfigMapKeyRef != nil:
			if v, ok := get(e.ValueFrom.ConfigMapKeyRef.Name)[e.ValueFrom.ConfigMapKeyRef.Key]; ok {
				env[e.Name] = v
			}
		}
	}
	cfg.ReportTTL = env["OPERATOR_SCANNER_REPORT_TTL"]
	cfg.ConcurrentScanJobs, _ = strconv.Atoi(env["OPERATOR_CONCURRENT_SCAN_JOBS_LIMIT"])
	cfg.ScanJobTimeout = env["OPERATOR_SCAN_JOB_TIMEOUT"]
	cfg.ScanJobRetryAfter = env["OPERATOR_SCAN_JOB_RETRY_AFTER"]
	for _, s := range trivyScanners {
		if v, ok := env[s.env]; ok {
			cfg.Scanners = append(cfg.Scanners, TrivyScanner{Name: s.name, Enabled: v == "true"})
		}
	}
	if v, ok := env["OPERATOR_VULNERABILITY_SCANNER_SCAN_ONLY_CURRENT_REVISIONS"]; ok {
		b := v == "true"
		cfg.CurrentRevisionsOnly = &b
	}
	list := func(k string) []string {
		var out []string
		for _, s := range strings.Split(env[k], ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	cfg.TargetNamespaces = list("OPERATOR_TARGET_NAMESPACES")
	cfg.ExcludeNamespaces = list("OPERATOR_EXCLUDE_NAMESPACES")
	cfg.TargetWorkloads = list("OPERATOR_TARGET_WORKLOADS")
	return cfg
}
