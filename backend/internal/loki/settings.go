package loki

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Settings are the loki module's per-context settings (settings.json's
// moduleSettings.loki). All empty = discover automatically.
type Settings struct {
	// Namespace and Service name the query endpoint by hand, for setups
	// discovery doesn't recognise. When set, discovery is skipped.
	Namespace string `json:"namespace,omitempty"`
	Service   string `json:"service,omitempty"`
	// Port is the Service port, a number or a name (default 3100).
	Port string `json:"port,omitempty"`
	// PathPrefix is where the API is served, e.g. /loki-prefix.
	PathPrefix string `json:"pathPrefix,omitempty"`
	// Tenant is sent as the X-Scope-OrgID header (multi-tenant Loki).
	Tenant string `json:"tenant,omitempty"`
	// Labels override the detected stream labels, per field.
	Labels *LabelMap `json:"labels,omitempty"`
}

// LabelMap names the stream labels holding the namespace, pod and
// container of a log line.
type LabelMap struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
}

var labelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func (s Settings) manual() bool {
	return s.Namespace != "" || s.Service != "" || s.Port != "" || s.PathPrefix != ""
}

// Validate checks settings before they are saved.
func (s Settings) Validate() error {
	if s.manual() && (s.Namespace == "" || s.Service == "") {
		return fmt.Errorf("namespace and service are required together")
	}
	if strings.ContainsAny(s.Tenant, "\r\n") || len(s.Tenant) > 256 {
		return fmt.Errorf("tenant is not a valid X-Scope-OrgID")
	}
	if l := s.Labels; l != nil {
		for _, n := range []string{l.Namespace, l.Pod, l.Container} {
			if n != "" && !labelName.MatchString(n) {
				return fmt.Errorf("label %q is not a valid Loki label name", n)
			}
		}
	}
	return nil
}

// instance is the Instance a manual override stands for.
func (s Settings) instance() *Instance {
	port := s.Port
	if port == "" {
		port = "3100"
	}
	scheme := "http"
	if port == "443" || port == "https" {
		scheme = "https"
	}
	return &Instance{
		ID: s.Namespace + "/" + s.Service, Namespace: s.Namespace, Service: s.Service, Port: port,
		Scheme: scheme, PathPrefix: trimPrefix(s.PathPrefix), Source: "settings",
	}
}

// SettingsSource returns the module settings of a kube context. The server
// sets it; nil = none.
var SettingsSource func(kubeContext string) Settings

// ValidateSettings checks a PUT body (unknown fields refused).
func ValidateSettings(raw json.RawMessage) error {
	var s Settings
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return err
	}
	return s.Validate()
}
