package server

import (
	"encoding/json"

	"github.com/matty234/k8sman/backend/internal/httpx"
	"github.com/matty234/k8sman/backend/internal/loki"
)

// lokiModule reads logs from Grafana Loki in the cluster (/api/loki/*), for
// pods that are gone or ranges the kubelet no longer keeps. Read-only: it
// only issues GETs through the API server's service proxy.
type lokiModule struct{}

func (m *lokiModule) Name() string { return "loki" }

func (m *lokiModule) Routes(r httpx.Router, d Deps) {
	loki.Register(r, d.Mgr)
	loki.SettingsSource = func(kubeContext string) loki.Settings {
		var s loki.Settings
		_, _ = d.Settings.ModuleSettings(m.Name(), kubeContext, &s)
		return s
	}
}

// ValidateSettings implements Configurable.
func (m *lokiModule) ValidateSettings(raw json.RawMessage) error { return loki.ValidateSettings(raw) }
