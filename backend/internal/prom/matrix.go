package prom

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/matty234/k8sman/backend/internal/cluster"
)

// RangeSample is one series of a range query: [unix seconds, value]
// points (NaN and ±Inf dropped).
type RangeSample struct {
	Metric map[string]string
	Points [][2]float64
}

// QueryRangeAt runs a range query against Prometheus instance ("" = the
// default) of the active context, with the limits of /api/prom/query_range
// (query length, at most maxRange and maxPoints per series, at most
// maxSeries series). It is for backend features that draw history, e.g.
// plugin charts.
func QueryRangeAt(ctx context.Context, c *cluster.Clients, instance, query string, start, end time.Time, step time.Duration) ([]RangeSample, *Instance, error) {
	if err := validateQuery(query); err != nil {
		return nil, nil, &UpstreamError{Status: 400, Message: err.Error()}
	}
	span := end.Sub(start)
	if span <= 0 || span > maxRange || step < time.Second || float64(span)/float64(step) > maxPoints {
		return nil, nil, &UpstreamError{Status: 400, Message: fmt.Sprintf("invalid range %s with step %s", span, step)}
	}
	e := envFor(c)
	s := shared.get(ctx, e, false)
	p := s.Default(KindPrometheus, instance)
	if p == nil || !p.Reachable {
		return nil, nil, ErrNoPrometheus
	}
	res, err := runRangeQuery(ctx, e.req, p, query, RangeParams{Start: start, End: end, Step: step})
	if err != nil {
		return nil, p, err
	}
	if res.ResultType != "matrix" {
		return nil, p, &UpstreamError{Status: 422, Message: fmt.Sprintf("expected a matrix result, got %q", res.ResultType)}
	}
	var d []struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	if err := json.Unmarshal(res.Result, &d); err != nil {
		return nil, p, &UpstreamError{Status: 502, Message: "decode query result: " + err.Error()}
	}
	out := make([]RangeSample, 0, len(d))
	for _, r := range d {
		pts := make([][2]float64, 0, len(r.Values))
		for _, v := range r.Values {
			t, ok1 := v[0].(float64)
			sv, ok2 := v[1].(string)
			if !ok1 || !ok2 {
				continue
			}
			f, err := strconv.ParseFloat(sv, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				continue
			}
			pts = append(pts, [2]float64{t, f})
		}
		out = append(out, RangeSample{Metric: r.Metric, Points: pts})
	}
	return out, p, nil
}
