package loki

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Limits. MaxLines matches the viewer's buffer (kMaxLogLines); Loki
// refuses pages over its own max_entries_limit_per_query (5000 by default),
// so larger requests are read in pages.
const (
	MaxLines    = 10000
	DefaultLine = 5000
	pageSize    = 5000
	smallPage   = 1000
	maxRange    = 31 * 24 * time.Hour
)

// Query is a validated log query.
type Query struct {
	// Namespace is "" for every namespace.
	Namespace string
	// Pods are exact pod names; PodRegex is a RE2 pattern Loki anchors.
	// At most one of the two.
	Pods     []string
	PodRegex string
	// Container is "" for every container.
	Container  string
	Start, End time.Time
	Limit      int
}

// Line is one log line with the pod it came from.
type Line struct {
	Namespace string `json:"namespace,omitempty"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	TS        string `json:"ts"`
	Line      string `json:"line"`
}

// Result is the payload of GET /api/loki/logs.
type Result struct {
	// Lines are oldest first.
	Lines []Line `json:"lines"`
	// Truncated is true when Limit was reached: the range may hold older
	// lines too (these are the newest Limit).
	Truncated bool   `json:"truncated,omitempty"`
	Limit     int    `json:"limit"`
	Query     string `json:"query"`
	Loki      string `json:"loki"`
}

// quote renders s as a LogQL string literal (Go syntax).
func quote(s string) string { return strconv.Quote(s) }

// Selector builds the LogQL stream selector for q with the label mapping m.
// Loki needs one non-empty matcher, so "every namespace" is namespace=~".+".
func Selector(m LabelMap, q Query) (string, error) {
	var parts []string
	if q.Namespace == "" {
		parts = append(parts, m.Namespace+`=~".+"`)
	} else {
		parts = append(parts, m.Namespace+"="+quote(q.Namespace))
	}
	switch {
	case len(q.Pods) > 0 && q.PodRegex != "":
		return "", fmt.Errorf("pods and podRegex are exclusive")
	case len(q.Pods) == 1:
		parts = append(parts, m.Pod+"="+quote(q.Pods[0]))
	case len(q.Pods) > 1:
		quoted := make([]string, len(q.Pods))
		for i, p := range q.Pods {
			quoted[i] = regexp.QuoteMeta(p)
		}
		parts = append(parts, m.Pod+"=~"+quote(strings.Join(quoted, "|")))
	case q.PodRegex != "":
		if _, err := regexp.Compile(q.PodRegex); err != nil {
			return "", fmt.Errorf("podRegex: %v", err)
		}
		parts = append(parts, m.Pod+"=~"+quote(q.PodRegex))
	}
	if q.Container != "" {
		parts = append(parts, m.Container+"="+quote(q.Container))
	}
	return "{" + strings.Join(parts, ",") + "}", nil
}

// ParseQuery reads namespace, pods (comma-separated), podRegex, container,
// sinceSeconds or start/end (RFC3339; default the last hour) and limit.
func ParseQuery(v url.Values, now time.Time) (Query, error) {
	q := Query{Namespace: v.Get("namespace"), PodRegex: v.Get("podRegex"), Container: v.Get("container"), End: now, Limit: DefaultLine}
	for _, p := range strings.Split(v.Get("pods"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			q.Pods = append(q.Pods, p)
		}
	}
	var err error
	if s := v.Get("end"); s != "" {
		if q.End, err = time.Parse(time.RFC3339Nano, s); err != nil {
			return q, fmt.Errorf("end: %v", err)
		}
	}
	q.Start = q.End.Add(-time.Hour)
	if s := v.Get("sinceSeconds"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return q, fmt.Errorf("sinceSeconds must be a positive number")
		}
		q.Start = q.End.Add(-time.Duration(n) * time.Second)
	}
	if s := v.Get("start"); s != "" {
		if q.Start, err = time.Parse(time.RFC3339Nano, s); err != nil {
			return q, fmt.Errorf("start: %v", err)
		}
	}
	if !q.Start.Before(q.End) || q.End.Sub(q.Start) > maxRange {
		return q, fmt.Errorf("the time range must be positive and at most %d days", int(maxRange.Hours()/24))
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return q, fmt.Errorf("limit must be a positive number")
		}
		q.Limit = min(n, MaxLines)
	}
	return q, nil
}

type entry struct {
	ts     int64 // Unix nanoseconds
	line   string
	stream map[string]string
}

type streamsData struct {
	ResultType string `json:"resultType"`
	Result     []struct {
		Stream map[string]string `json:"stream"`
		Values [][]string        `json:"values"`
	} `json:"result"`
}

// Run reads the newest q.Limit lines of the range (paging backwards through
// Loki) and returns them oldest first.
func Run(ctx context.Context, r requester, in *Instance, q Query) (*Result, error) {
	sel, err := Selector(in.Labels, q)
	if err != nil {
		return nil, err
	}
	res := &Result{Lines: []Line{}, Limit: q.Limit, Query: sel, Loki: in.ID}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	var all []entry
	end, start := q.End.UnixNano(), q.Start.UnixNano()
	size := min(pageSize, q.Limit)
	for len(all) < q.Limit && end > start {
		want := min(size, q.Limit-len(all))
		page, err := queryPage(ctx, r, in, sel, start, end, want)
		var ue *UpstreamError
		if err != nil && size > smallPage && errors.As(err, &ue) && strings.Contains(ue.Message, "max entries limit") {
			size = smallPage // this Loki allows smaller pages only
			continue
		}
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < want {
			break
		}
		oldest := page[0].ts
		for _, e := range page {
			oldest = min(oldest, e.ts)
		}
		end = oldest // exclusive in Loki
	}
	if len(all) >= q.Limit {
		res.Truncated = true
	}
	// Newest first -> keep the newest Limit -> oldest first.
	sort.SliceStable(all, func(i, j int) bool { return all[i].ts > all[j].ts })
	if len(all) > q.Limit {
		all = all[:q.Limit]
	}
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		res.Lines = append(res.Lines, Line{
			Namespace: e.stream[in.Labels.Namespace], Pod: e.stream[in.Labels.Pod], Container: e.stream[in.Labels.Container],
			TS: time.Unix(0, e.ts).UTC().Format(time.RFC3339Nano), Line: e.line,
		})
	}
	return res, nil
}

// queryPage reads up to limit lines, newest first, from [start, end).
func queryPage(ctx context.Context, r requester, in *Instance, sel string, start, end int64, limit int) ([]entry, error) {
	var d streamsData
	err := getData(ctx, r, in, "/loki/api/v1/query_range", url.Values{
		"query": {sel}, "start": {strconv.FormatInt(start, 10)}, "end": {strconv.FormatInt(end, 10)},
		"limit": {strconv.Itoa(limit)}, "direction": {"backward"},
	}, &d)
	if err != nil {
		return nil, err
	}
	if d.ResultType != "streams" {
		return nil, &UpstreamError{Status: 502, Message: "unexpected loki result type " + d.ResultType}
	}
	var out []entry
	for _, s := range d.Result {
		for _, v := range s.Values {
			if len(v) < 2 {
				continue
			}
			ts, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				continue
			}
			out = append(out, entry{ts: ts, line: v[1], stream: s.Stream})
		}
	}
	return out, nil
}
