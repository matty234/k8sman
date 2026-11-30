package plugins

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"
	"gopkg.in/yaml.v3"

	"github.com/matty234/k8sman/backend/internal/cluster"
)

// Chart blocks (since 0.2.26) draw Prometheus history in a panel. The
// panel render resolves only the block's label, format and max; the data
// comes later, when the chart is on screen, from Host.Chart: the host picks
// the window and step (the range picker of the app's own history charts),
// evaluates each series' query with rateWindow set for that step, and runs
// the range queries through the Lookup (the Prometheus module), so a
// plugin still never reaches the network itself.

// varRateWindow is the chart queries' rate window ("2m"), derived from the
// step as the app's own charts derive theirs.
const varRateWindow = "rateWindow"

// Chart limits: series a chart draws (more are left out, with a note), and
// how long one chart's queries may take together.
const (
	chartSeriesLimit = 10
	chartTimeout     = 20 * time.Second
	// chartPoints is about how many points a series has (the app's charts:
	// range / 240).
	chartPoints = 240
	// chartMaxRange is the longest window a chart asks for.
	chartMaxRange = 31 * 24 * time.Hour
)

// RangeLookup is a Lookup that also runs range queries (for charts).
type RangeLookup interface {
	// QueryRange runs a PromQL range query (instance "" = the default
	// Prometheus). ErrNoPrometheus when there is none.
	QueryRange(ctx context.Context, instance, query string, start, end time.Time, step time.Duration) ([]RangeSeries, error)
}

// RangeSeries is one series of a range query: [unix seconds, value] points.
type RangeSeries struct {
	Labels map[string]string `json:"labels"`
	Points [][2]float64      `json:"points"`
}

// ChartOut is a chart's data for one window (GET /api/plugins/chart).
type ChartOut struct {
	Series []ChartSeriesOut `json:"series"`
	// Start, End (Unix seconds) and Step (seconds) are the window queried.
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Step  float64 `json:"step"`
	// Notes say what couldn't be drawn (no Prometheus, a failed query,
	// series left out).
	Notes []string `json:"notes,omitempty"`
}

// ChartSeriesOut is one drawn series.
type ChartSeriesOut struct {
	Name string `json:"name"`
	// Style is data, line or dashed (reference lines).
	Style  string       `json:"style"`
	Points [][2]float64 `json:"points"`
}

// ChartStep is the step and rate window for a window of length rng: about
// 240 points, and a window of at least four steps and 2m (so a 30s scrape
// interval always has samples). The app's charts use the same rule.
func ChartStep(rng time.Duration) (time.Duration, string) {
	step := max(time.Second, (rng / chartPoints).Truncate(time.Second))
	w := max(120, int(step.Seconds())*4)
	if w%60 == 0 {
		return step, strconv.Itoa(w/60) + "m"
	}
	return step, strconv.Itoa(w) + "s"
}

// chartProg is a compiled chart block: its series' queries. ref names it
// to Host.Chart ("<kind key>#<index>").
type chartProg struct {
	ref    string
	b      *Block
	series []seriesProg
}

type seriesProg struct {
	s        *ChartSeries
	query    *program
	instance string
}

// validateChart checks a chart block's own fields.
func (b *Block) validateChart(d *decoder, n *yaml.Node) {
	if b.Format != "" && !slices.Contains(chartFormats, b.Format) {
		d.errAt(resolve(field(n, "format")), "a chart's format must be one of %s", strings.Join(chartFormats, ", "))
	}
	sn := resolve(field(n, "series"))
	switch {
	case len(b.Series) == 0:
		d.errAt(orNode(sn, n), "a chart block needs series (a list of {label, query} or {label, metric})")
	case len(b.Series) > chartSeriesLimit:
		d.errAt(sn, "a chart has at most %d series", chartSeriesLimit)
	}
	for i, s := range b.Series {
		var in *yaml.Node
		if sn != nil && i < len(sn.Content) {
			in = resolve(sn.Content[i])
		}
		if s.Query.IsSet() == (s.Metric != "") {
			d.errAt(orNode(in, n), "a chart series needs one of query and metric")
		}
		if s.Metric != "" && s.Instance != "" {
			d.errAt(resolve(field(in, "instance")), "a metric series uses its metric's instance")
		}
		if s.Style != "" && !slices.Contains(chartStyles, s.Style) {
			d.errAt(resolve(field(in, "style")), "style must be one of %s", strings.Join(chartStyles, ", "))
		}
		if s.LabelFrom != "" && !identRe.MatchString(s.LabelFrom) {
			d.errAt(resolve(field(in, "labelFrom")), "labelFrom must be a Prometheus label name")
		}
	}
}

// validateCharts checks what chart blocks in secs need of the manifest:
// permissions.prometheus, the metrics their series name, and minAppVersion.
func (k *Kind) validateCharts(d *decoder, m *Manifest, secs []Section, used *usage) {
	for _, s := range secs {
		for _, b := range s.Blocks {
			if b.Type != "chart" {
				continue
			}
			if !m.Permissions.Prometheus {
				d.diags = append(d.diags, d.diagAt(b.pos, false, "a chart block needs permissions.prometheus: true"))
			}
			used.prometheus = true
			if !versionAtLeast(m.MinAppVersion, chartsVersion) {
				d.diags = append(d.diags, d.diagAt(b.pos, true, "the chart block needs k8sman ≥ %s: set minAppVersion: %q so older apps say so instead of failing to load", chartsVersion, chartsVersion))
			}
			for _, sr := range b.Series {
				if _, ok := k.Metrics[sr.Metric]; sr.Metric != "" && !ok {
					d.diags = append(d.diags, d.diagAt(b.pos, false, "chart series metric %q: the kind has no such metrics entry", sr.Metric))
				}
			}
		}
	}
}

// compileChart compiles chart block b's series into c.kp.charts.
func (c *compiler) compileChart(b *Block) *chartProg {
	if c.chart == nil {
		env, err := c.base.Extend(cel.Variable(varRateWindow, cel.StringType))
		if err != nil {
			c.diags = append(c.diags, c.d.diagAt(b.pos, false, "CEL environment: %v", err))
			return nil
		}
		c.chart = env
	}
	cp := &chartProg{ref: c.kp.key + "#" + itoa(len(c.kp.charts)), b: b}
	for i := range b.Series {
		s := &b.Series[i]
		sp := seriesProg{s: s, instance: s.Instance}
		if s.Metric != "" {
			for _, mp := range c.kp.metrics {
				if mp.name == s.Metric {
					sp.query, sp.instance = mp.query, mp.metric.Instance
				}
			}
		} else {
			sp.query = c.restrict(s.Query, c.chart, cel.StringType, panelCostLimit, "chart queries", false, false, true)
		}
		cp.series = append(cp.series, sp)
	}
	c.kp.charts = append(c.kp.charts, cp)
	return cp
}

// Chart is chart ref's data for obj, plugin pluginID's block, over the
// window of length rng ending at end (zero = now).
func (h *Host) Chart(env Env, rt cluster.ResourceType, obj map[string]any, pluginID, ref string, rng time.Duration, end time.Time) (ChartOut, error) {
	p := h.Get(pluginID)
	if p == nil {
		return ChartOut{}, fmt.Errorf("plugin %q isn't loaded", pluginID)
	}
	if end.IsZero() {
		end = time.Now()
	}
	out, _, err := p.chart(env, rt, obj, ref, rng, end)
	return out, err
}

// chart evaluates chart ref of p for obj and runs its queries; queries are
// the PromQL it ran (for snapshots).
func (p *Plugin) chart(env Env, rt cluster.ResourceType, obj map[string]any, ref string, rng time.Duration, end time.Time) (ChartOut, []string, error) {
	if rng <= 0 || rng > chartMaxRange {
		return ChartOut{}, nil, fmt.Errorf("range must be between 1s and %d days", int(chartMaxRange.Hours()/24))
	}
	key, _, _ := strings.Cut(ref, "#")
	var cp *chartProg
	var kp *kindProgs
	for _, e := range p.entriesFor(rt) {
		if e.key != key {
			continue
		}
		for _, c := range e.charts {
			if c.ref == ref {
				cp, kp = c, e
			}
		}
	}
	if cp == nil {
		return ChartOut{}, nil, fmt.Errorf("plugin %s has no chart %q for %s", p.ID(), ref, KindKey(rt))
	}
	step, window := ChartStep(rng)
	// Ends on a step, so charts opened within a step share cached answers.
	end = end.Truncate(step)
	start := end.Add(-rng)
	out := ChartOut{Series: []ChartSeriesOut{}, Start: unixSeconds(start), End: unixSeconds(end), Step: step.Seconds()}
	o := obj
	if key == "*" {
		o = withKind(rt, obj)
	}
	r := &renderer{ctx: context.Background(), act: newActivation(kp, prepareObject(kp.key, o), env.Context, env.now())}
	r.act.rateWindow = window
	var ns notes
	queries := make([]string, len(cp.series))
	for i, sp := range cp.series {
		v, err := r.eval(sp.query)
		if err != nil {
			ns.add("%s: %v", seriesName(cp, sp), err)
			continue
		}
		queries[i], _ = v.(string)
	}
	results := make([][]RangeSeries, len(cp.series))
	errs := make([]error, len(cp.series))
	rl, _ := env.Lookup.(RangeLookup)
	if rl == nil {
		ns.add("Prometheus isn't available here: no history.")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), chartTimeout)
		defer cancel()
		var wg sync.WaitGroup
		for i, q := range queries {
			if q == "" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i], errs[i] = rl.QueryRange(ctx, cp.series[i].instance, q, start, end, step)
			}()
		}
		wg.Wait()
	}
	left := 0
	for i, sp := range cp.series {
		if err := errs[i]; err != nil {
			if errors.Is(err, ErrNoPrometheus) {
				ns.add("Prometheus isn't available: no history.")
			} else {
				ns.add("%s: %v", seriesName(cp, sp), err)
			}
			continue
		}
		for j, rs := range results[i] {
			if len(out.Series) >= chartSeriesLimit {
				left++
				continue
			}
			out.Series = append(out.Series, ChartSeriesOut{Name: rangeSeriesName(cp, sp, rs, len(results[i]), j), Style: orDefault(sp.s.Style, "data"), Points: rs.Points})
		}
	}
	if left > 0 {
		ns.add("%d more series aren't drawn (a chart draws at most %d).", left, chartSeriesLimit)
	}
	out.Notes = ns
	return out, queries, nil
}

// seriesName names series sp in notes.
func seriesName(cp *chartProg, sp seriesProg) string {
	switch {
	case sp.s.Label != "":
		return strings.TrimSpace(cp.b.Label + " " + sp.s.Label)
	case sp.s.Metric != "":
		return strings.TrimSpace(cp.b.Label + " (metrics." + sp.s.Metric + ")")
	}
	return orDefault(cp.b.Label, "chart")
}

// rangeSeriesName names the j-th of n series series sp's query returned:
// labelFrom's value (after the label), else the label (with the series'
// labels when there are several), else the chart's label.
func rangeSeriesName(cp *chartProg, sp seriesProg, rs RangeSeries, n, j int) string {
	s := sp.s
	if s.LabelFrom != "" {
		v := rs.Labels[s.LabelFrom]
		if v == "" {
			v = "series " + strconv.Itoa(j+1)
		}
		return strings.TrimSpace(s.Label + " " + v)
	}
	name := orDefault(s.Label, cp.b.Label)
	if n == 1 {
		return name
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(rs.Labels)) {
		if k != "__name__" {
			parts = append(parts, k+"="+rs.Labels[k])
		}
	}
	if len(parts) == 0 {
		return name + " " + strconv.Itoa(j+1)
	}
	return strings.TrimSpace(name + " " + strings.Join(parts, ","))
}

func unixSeconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// chartSummary is what a fixture's snapshot shows of chart block ref: the
// queries run over the last hour and, per series, its point count and last
// value (not every point).
func (p *Plugin) chartSummary(env Env, rt cluster.ResourceType, obj map[string]any, ref string) map[string]any {
	const rng = time.Hour
	out, queries, err := p.chart(env, rt, obj, ref, rng, env.now())
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	_, window := ChartStep(rng)
	sum := map[string]any{"range": "1h", "step": humanStep(time.Duration(out.Step * float64(time.Second))), "rateWindow": window, "queries": queries}
	var series []any
	for _, s := range out.Series {
		e := map[string]any{"name": s.Name, "points": len(s.Points)}
		if s.Style != "data" {
			e["style"] = s.Style
		}
		if len(s.Points) > 0 {
			e["last"] = s.Points[len(s.Points)-1][1]
		}
		series = append(series, e)
	}
	if series != nil {
		sum["series"] = series
	}
	if len(out.Notes) > 0 {
		sum["notes"] = []string(out.Notes)
	}
	return sum
}

func humanStep(d time.Duration) string {
	if d%time.Minute == 0 {
		return strconv.Itoa(int(d.Minutes())) + "m"
	}
	return strconv.Itoa(int(d.Seconds())) + "s"
}

// RangeAnswer is a fixture's canned answer to a range query: one series,
// its values spread evenly over the window, ending at its end.
type RangeAnswer struct {
	Labels map[string]string `yaml:"labels"`
	Values []float64         `yaml:"values"`
}

// QueryRange answers from test.yaml's ranges, else from its metrics as a
// flat line (one point per step), so a chart of a declared metric draws
// without another answer.
func (f *fixtureLookup) QueryRange(_ context.Context, _, query string, start, end time.Time, step time.Duration) ([]RangeSeries, error) {
	if f.metrics == nil && f.ranges == nil {
		return nil, ErrNoPrometheus
	}
	if answers, ok := f.ranges[query]; ok {
		out := make([]RangeSeries, len(answers))
		for i, a := range answers {
			pts := make([][2]float64, len(a.Values))
			for j, v := range a.Values {
				pts[j] = [2]float64{unixSeconds(end.Add(-time.Duration(len(a.Values)-1-j) * step)), v}
			}
			out[i] = RangeSeries{Labels: a.Labels, Points: pts}
		}
		return out, nil
	}
	var out []RangeSeries
	n := int(math.Floor(float64(end.Sub(start))/float64(step))) + 1
	for _, s := range f.metrics[query] {
		pts := make([][2]float64, n)
		for j := range pts {
			pts[j] = [2]float64{unixSeconds(start.Add(time.Duration(j) * step)), s.Value}
		}
		out = append(out, RangeSeries{Labels: s.Labels, Points: pts})
	}
	return out, nil
}
