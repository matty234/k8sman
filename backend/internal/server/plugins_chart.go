package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/httpx"
	"github.com/matty234/k8sman/backend/internal/plugins"
	"github.com/matty234/k8sman/backend/internal/prom"
)

// Plugin chart blocks (docs/PLUGINS.md §4): GET /api/plugins/chart draws
// one chart of a plugin's panel for an object over a window the UI's range
// picker chose. The plugin host evaluates the series' queries; they run
// through the Prometheus module (QueryRangeAt), only while it is on, and
// their answers are reused for pluginMetricTTL per query and window.

// handlePluginChart answers ?<resource>&name&plugin&chart&range=<seconds>
// [&end=<unix seconds>] with a plugins.ChartOut.
func (s *Server) handlePluginChart(w http.ResponseWriter, r *http.Request) {
	if !s.pluginsOn() {
		writeErr(w, httpx.BadRequest("plugins are off"))
		return
	}
	c, rq, err := s.parseResource(r.Context(), r)
	if err != nil {
		writeErr(w, err)
		return
	}
	q := r.URL.Query()
	name, plugin, ref := q.Get("name"), q.Get("plugin"), q.Get("chart")
	if name == "" || plugin == "" || ref == "" {
		writeErr(w, httpx.BadRequest("name, plugin and chart are required"))
		return
	}
	secs, err := strconv.ParseFloat(q.Get("range"), 64)
	if err != nil || secs < 1 {
		writeErr(w, httpx.BadRequest("range must be a number of seconds"))
		return
	}
	var end time.Time
	if v := q.Get("end"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			writeErr(w, httpx.BadRequest("end must be Unix seconds"))
			return
		}
		sec, frac := math.Modf(f)
		end = time.Unix(int64(sec), int64(frac*1e9))
	}
	u, err := s.pluginObject(r.Context(), c, rq, name)
	if err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.plugins.Chart(s.pluginEnv(c), rq.Type, u.Object, plugin, ref, time.Duration(secs*float64(time.Second)), end)
	if err != nil {
		writeErr(w, httpx.BadRequest("%v", err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (l *pluginLookup) QueryRange(ctx context.Context, instance, query string, start, end time.Time, step time.Duration) ([]plugins.RangeSeries, error) {
	if l.s.settings.ModuleDisabled("prometheus") {
		return nil, plugins.ErrNoPrometheus
	}
	return pluginRanges.query(ctx, l.c, instance, query, start, end, step)
}

// pluginRanges keeps plugin chart answers (and errors) per context,
// instance, query and window, for pluginMetricTTL: a panel re-rendered, or
// a chart reopened within a step (windows end on a step), costs nothing.
var pluginRanges pluginRangeCache

type pluginRangeCache struct {
	mu sync.Mutex
	m  map[string]pluginRange
}

type pluginRange struct {
	at     time.Time
	series []plugins.RangeSeries
	err    error
}

func (rc *pluginRangeCache) query(ctx context.Context, c *cluster.Clients, instance, query string, start, end time.Time, step time.Duration) ([]plugins.RangeSeries, error) {
	key := fmt.Sprintf("%p|%s|%d|%d|%d|%s", c, instance, start.Unix(), end.Unix(), step/time.Second, query)
	rc.mu.Lock()
	if e, ok := rc.m[key]; ok && time.Since(e.at) < pluginMetricTTL {
		rc.mu.Unlock()
		return e.series, e.err
	}
	rc.mu.Unlock()
	res, _, err := prom.QueryRangeAt(ctx, c, instance, query, start, end, step)
	var ue *prom.UpstreamError
	if errors.As(err, &ue) && ue.NoInstance {
		err = plugins.ErrNoPrometheus
	}
	series := make([]plugins.RangeSeries, len(res))
	for i, r := range res {
		series[i] = plugins.RangeSeries{Labels: r.Metric, Points: r.Points}
	}
	rc.mu.Lock()
	if rc.m == nil {
		rc.m = map[string]pluginRange{}
	}
	for k, e := range rc.m {
		if time.Since(e.at) >= pluginMetricTTL {
			delete(rc.m, k)
		}
	}
	rc.m[key] = pluginRange{at: time.Now(), series: series, err: err}
	rc.mu.Unlock()
	return series, err
}
