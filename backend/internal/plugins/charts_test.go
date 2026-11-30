package plugins

import (
	"strings"
	"testing"
	"time"
)

const chartManifest = `apiVersion: k8sman.dev/v1
id: charts
name: Charts
version: 1.0.0
minAppVersion: 0.2.26
permissions:
  read: [example.com/Widget]
  prometheus: true
kinds:
  example.com/Widget:
    metrics:
      mem:
        query: '"widget_mem{name=" + promQuote(object.metadata.name) + "}"'
    panel:
      sections:
        - title: History
          blocks:
            - type: chart
              label: Traffic
              format: bytesPerSecond
              max: double(object.spec.size)
              events: true
              series:
                - labelFrom: direction
                  query: '"sum by (direction) (rate(widget_bytes{name=" + promQuote(object.metadata.name) + "}[" + rateWindow + "]))"'
                - label: limit
                  metric: mem
                  style: dashed
`

// A chart block renders its label, format, max and a ref; its data, asked
// for later over a window, runs each series' query with rateWindow set for
// the step (a metric series reuses the metric's query), names the series
// and keeps the style. The block needs permissions.prometheus, and
// validate warns without minAppVersion 0.2.26.
func TestChartBlock(t *testing.T) {
	h := demoHost(t, chartManifest)
	end := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	traffic := `sum by (direction) (rate(widget_bytes{name="w1"}[2m]))`
	lk := &fixtureLookup{
		metrics: map[string][]Sample{`widget_mem{name="w1"}`: {{Value: 64}}},
		ranges: map[string][]RangeAnswer{traffic: {
			{Labels: map[string]string{"direction": "receive"}, Values: []float64{1, 2, 3}},
			{Labels: map[string]string{"direction": "transmit"}, Values: []float64{4, 5}},
		}},
	}
	env := Env{Context: "demo", Now: end, Lookup: lk}
	panels := h.Panels(env, widgetType, widgetObj("w1", 7))
	if len(panels) != 1 || len(panels[0].Errors) > 0 || len(panels[0].Sections) != 1 {
		t.Fatalf("panels = %+v", panels)
	}
	b := panels[0].Sections[0].Blocks[0]
	if b["type"] != "chart" || b["label"] != "Traffic" || b["format"] != "bytesPerSecond" || b["max"] != 7.0 || b["events"] != true || b["chart"] != "example.com/Widget#0" {
		t.Fatalf("block = %+v", b)
	}
	out, err := h.Chart(env, widgetType, widgetObj("w1", 7), "charts", "example.com/Widget#0", time.Hour, end)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range out.Series {
		got = append(got, s.Name+"/"+s.Style+"/"+itoa(len(s.Points)))
	}
	// A 1h window: a 15s step (241 points for the flat metric line).
	if strings.Join(got, " ") != "receive/data/3 transmit/data/2 limit/dashed/241" || out.Step != 15 || len(out.Notes) != 0 {
		t.Fatalf("chart = %v, step %v, notes %v", got, out.Step, out.Notes)
	}
	if out.Series[1].Points[1] != [2]float64{float64(end.Unix()), 5} {
		t.Fatalf("points = %v", out.Series[1].Points)
	}

	noVersion := strings.Replace(chartManifest, "minAppVersion: 0.2.26\n", "", 1)
	if d := diagsOf(t, noVersion); !strings.Contains(d, `the chart block needs k8sman ≥ 0.2.26: set minAppVersion: "0.2.26"`) {
		t.Fatalf("no minAppVersion: %s", d)
	}
	noProm := strings.Replace(chartManifest, "  prometheus: true\n", "", 1)
	noProm = strings.Replace(noProm, "    metrics:\n      mem:\n        query: '\"widget_mem{name=\" + promQuote(object.metadata.name) + \"}\"'\n", "", 1)
	if d := diagsOf(t, noProm); !strings.Contains(d, "a chart block needs permissions.prometheus: true") || !strings.Contains(d, `chart series metric "mem": the kind has no such metrics entry`) {
		t.Fatalf("no prometheus: %s", d)
	}
}
