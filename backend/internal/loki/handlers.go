package loki

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/httpx"
)

// shared caches discovery for the HTTP handlers.
var shared = newDiscoverer()

// Handler serves /api/loki/*.
type Handler struct {
	env  func() env
	disc *discoverer
	now  func() time.Time
}

func envFor(c *cluster.Clients) env {
	e := env{key: c.Context, typed: c.Typed, req: restRequester{rc: c.Typed.CoreV1().RESTClient()}}
	if SettingsSource != nil {
		e.settings = SettingsSource(c.Context)
		// A changed override must not be served from the old discovery.
		if b, _ := json.Marshal(e.settings); len(b) > 2 {
			e.key += "|" + string(b)
		}
	}
	return e
}

// Register mounts the Loki endpoints on mux. Every endpoint is a read.
func Register(mux httpx.Router, mgr *cluster.Manager) *Handler {
	h := &Handler{env: func() env { return envFor(mgr.Clients()) }, disc: shared, now: time.Now}
	mux.HandleFunc("GET /api/loki/status", h.handleStatus)
	mux.HandleFunc("GET /api/loki/logs", h.handleLogs)
	return h
}

func writeErr(w http.ResponseWriter, err error) {
	status, reason := http.StatusBadGateway, ""
	var ue *UpstreamError
	switch {
	case errors.As(err, &ue):
		switch {
		case ue.NoInstance, ue.Status == 404:
			status, reason = http.StatusNotFound, "NotFound"
		case ue.Status == 400 || ue.Status == 422:
			status = http.StatusUnprocessableEntity
		case ue.Status == 504:
			status = http.StatusGatewayTimeout
		case ue.Status == 401 || ue.Status == 403:
			status = http.StatusForbidden
		}
	case errors.Is(err, httpx.ErrBadRequest):
		status = http.StatusBadRequest
	}
	httpx.WriteError(w, status, reason, err.Error())
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, h.disc.get(r.Context(), h.env(), r.URL.Query().Get("refresh") == "true"))
}

// handleLogs answers a log query. Lines are never logged.
func (h *Handler) handleLogs(w http.ResponseWriter, r *http.Request) {
	q, err := ParseQuery(r.URL.Query(), h.now())
	if err != nil {
		writeErr(w, httpx.BadRequest("%v", err))
		return
	}
	e := h.env()
	s := h.disc.get(r.Context(), e, false)
	if !s.Found {
		writeErr(w, &UpstreamError{Status: 404, Message: "no Loki found in the cluster", NoInstance: true})
		return
	}
	res, err := Run(r.Context(), e.req, s.Instance, q)
	if err != nil {
		var ue *UpstreamError
		if !errors.As(err, &ue) {
			err = httpx.BadRequest("%v", err) // a bad selector input
		}
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
