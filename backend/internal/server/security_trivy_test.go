package server

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestTrivyConfigFrom(t *testing.T) {
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "trivy-operator", Namespace: "trivy-system"}}
	dep.Spec.Template.Spec.Containers = []corev1.Container{{
		Name:    "trivy-operator",
		EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "trivy-operator-config"}}}},
		Env: []corev1.EnvVar{
			{Name: "OPERATOR_EXCLUDE_NAMESPACES", Value: "a, b"},
			{Name: "OPERATOR_SCANNER_REPORT_TTL", Value: "48h"}, // env overrides envFrom
		},
	}}
	cfg := trivyConfigFrom(dep, func(name string) map[string]string {
		return map[string]string{"OPERATOR_SCANNER_REPORT_TTL": "24h", "OPERATOR_CONCURRENT_SCAN_JOBS_LIMIT": "3",
			"OPERATOR_VULNERABILITY_SCANNER_ENABLED": "true", "OPERATOR_SBOM_GENERATION_ENABLED": "false"}
	})
	if cfg.ReportTTL != "48h" || cfg.ConcurrentScanJobs != 3 || len(cfg.ExcludeNamespaces) != 2 || cfg.ExcludeNamespaces[1] != "b" {
		t.Errorf("config %+v", cfg)
	}
	if len(cfg.Scanners) != 2 || !cfg.Scanners[0].Enabled || cfg.Scanners[1].Name != "SBOM" || cfg.Scanners[1].Enabled {
		t.Errorf("scanners %+v", cfg.Scanners)
	}
}
