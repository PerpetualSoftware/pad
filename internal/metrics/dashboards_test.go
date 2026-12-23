package metrics

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// TestGrafanaDashboardsMatchExportedMetrics checks every expression in
// monitoring/grafana/*.json against what the registry exports (TASK-2037).
// A renamed metric or label breaks a dashboard silently: the panel just reads
// "No data".
func TestGrafanaDashboardsMatchExportedMetrics(t *testing.T) {
	exported := exportedSeries(t)

	files, err := filepath.Glob("../../monitoring/grafana/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("found no dashboards in monitoring/grafana")
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			exprs, err := dashboardExprs(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(exprs) == 0 {
				t.Fatal("found no expressions in the dashboard")
			}
			for _, e := range exprs {
				if err := checkExpr(e.expr, exported); err != nil {
					t.Errorf("%s: %v\n  in: %s", e.where, err, e.expr)
				}
			}
			t.Logf("checked %d expressions", len(exprs))
		})
	}
}

// TestDashboardExprCheck pins the checker itself: it must reject a wrong name
// or label, and must refuse syntax it does not know rather than skip it.
func TestDashboardExprCheck(t *testing.T) {
	exported := exportedSeries(t)
	for _, tc := range []struct{ expr, wantErr string }{
		{`sum by (route) (rate(pad_http_requests_total{status=~"5..", instance=~"$instance"}[5m]))`, ""},
		{`histogram_quantile(0.95, sum by (le) (rate(pad_http_request_duration_seconds_bucket[5m])))`, ""},
		{`(sum(rate(pad_http_requests_total[5m])) or vector(0)) / sum(rate(pad_http_requests_total[5m]))`, ""},
		{`topk(10, sum(pad_db_open_connections) by (instance) > 0)`, ""},
		{`label_values(pad_db_open_connections, instance)`, ""},

		{`rate(pad_http_request_total[5m])`, "pad_http_request_total is not exported"},
		{`pad_http_request_duration_seconds`, "pad_http_request_duration_seconds is not exported"},
		{`pad_http_requests_total_bucket`, "pad_http_requests_total_bucket is not exported"},
		{`pad_http_requests_total{path="/"}`, `no label "path"`},
		{`sum by (path) (rate(pad_http_requests_total[5m]))`, `no label "path"`},
		{`sum by (route) (sum by (status) (pad_http_requests_total))`, `no label "route"`},
		{`sum by (le) (rate(pad_http_requests_total[5m]))`, `no label "le"`},
		{`histogram_quantile(0.95, sum by (route) (rate(pad_http_request_duration_seconds_bucket[5m])))`, `no label "le"`},
		{`label_values(pad_http_requests_total, path)`, `no label "path"`},

		{``, "unexpected end"},
		{`sum(pad_db_open_connections`, "unexpected end"},
		{`made_up(pad_db_open_connections)`, "unsupported function made_up"},
		{`{__name__="pad_db_open_connections"}`, "unexpected"},
		{`pad_db_open_connections{instance}`, "unexpected"},
		{`pad_db_open_connections pad_db_idle_connections`, "unexpected"},
		{`pad_db_open_connections ? 1`, "cannot read"},
		{`1 + 2`, "names no metric"},
	} {
		err := checkExpr(tc.expr, exported)
		if tc.wantErr == "" {
			if err != nil {
				t.Errorf("%s: unexpected error: %v", tc.expr, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: got error %v, want one containing %q", tc.expr, err, tc.wantErr)
		}
	}
}

// exportedSeries returns every series name a scrape can contain, with its
// labels. Vecs export nothing until they are observed, so each gets one
// series first.
func exportedSeries(t *testing.T) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	m := New()
	m.RegisterRedisUp()
	m.RegisterDBCollector(db)
	m.RegisterStreamConnectionsCollector(func() int { return 0 })
	m.RegisterOAuthActiveTokensCollector(func() (int64, error) { return 0, nil })

	fields := reflect.ValueOf(m).Elem()
	for i := range fields.NumField() {
		var seed func(...string) error
		switch vec := fields.Field(i).Interface().(type) {
		case *prometheus.CounterVec:
			seed = func(v ...string) error { _, err := vec.GetMetricWithLabelValues(v...); return err }
		case *prometheus.GaugeVec:
			seed = func(v ...string) error { _, err := vec.GetMetricWithLabelValues(v...); return err }
		case *prometheus.HistogramVec:
			seed = func(v ...string) error { _, err := vec.GetMetricWithLabelValues(v...); return err }
		default:
			continue
		}
		// The vec does not say how many labels it has; the wrong count errors.
		n := 0
		for ; n < 10 && seed(make([]string, n)...) != nil; n++ {
		}
		if n == 10 {
			t.Fatalf("could not seed %s", fields.Type().Field(i).Name)
		}
	}

	families, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, f := range families {
		labels := []string{"instance", "job"} // added by Prometheus at scrape
		for _, l := range f.GetMetric()[0].GetLabel() {
			labels = append(labels, l.GetName())
		}
		name := f.GetName()
		switch f.GetType() {
		case dto.MetricType_HISTOGRAM:
			out[name+"_bucket"] = append(slices.Clone(labels), "le")
			out[name+"_sum"] = labels
			out[name+"_count"] = labels
		case dto.MetricType_SUMMARY:
			out[name] = append(slices.Clone(labels), "quantile")
			out[name+"_sum"] = labels
			out[name+"_count"] = labels
		default:
			out[name] = labels
		}
	}
	return out
}

type dashboardExpr struct{ where, expr string }

// dashboardExprs collects every "expr" at any depth, plus the query of each
// query-type template variable.
func dashboardExprs(raw []byte) ([]dashboardExpr, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	var out []dashboardExpr
	var walk func(where string, v any) error
	walk = func(where string, v any) error {
		switch v := v.(type) {
		case []any:
			for _, e := range v {
				if err := walk(where, e); err != nil {
					return err
				}
			}
		case map[string]any:
			if title, ok := v["title"].(string); ok {
				where = title
			}
			for k, e := range v {
				if k != "expr" {
					if err := walk(where, e); err != nil {
						return err
					}
					continue
				}
				s, ok := e.(string)
				if !ok {
					return fmt.Errorf("%s: expr is not a string", where)
				}
				out = append(out, dashboardExpr{where, s})
			}
		}
		return nil
	}
	if err := walk("dashboard", root); err != nil {
		return nil, err
	}

	templating, _ := root["templating"].(map[string]any)
	list, _ := templating["list"].([]any)
	for _, e := range list {
		v, _ := e.(map[string]any)
		if v["type"] != "query" {
			continue
		}
		where := fmt.Sprintf("variable %v", v["name"])
		q := v["query"]
		if obj, ok := q.(map[string]any); ok {
			q = obj["query"]
		}
		s, ok := q.(string)
		if !ok {
			return nil, fmt.Errorf("%s: query is not a string", where)
		}
		out = append(out, dashboardExpr{where, s})
	}
	return out, nil
}

// checkExpr parses the part of PromQL the dashboards use and checks each
// metric and label. Anything outside that part is an error: extend the parser
// instead of letting an expression go unchecked.
func checkExpr(expr string, exported map[string][]string) error {
	toks, err := promTokens(expr)
	if err != nil {
		return err
	}
	p := &promParser{toks: toks, exported: exported}
	if _, err := p.binary(); err != nil {
		return err
	}
	if p.peek() != "" {
		return fmt.Errorf("unexpected %q", p.peek())
	}
	if p.metrics == 0 {
		return fmt.Errorf("expression names no metric")
	}
	return nil
}

var (
	promToken = regexp.MustCompile(`^(?:"(?:[^"\\]|\\.)*"` + // string
		`|\[(?:\d+(?:ms|[smhdwy])|\$__rate_interval|\$__range|\$__interval)\]` + // range
		`|\d+(?:\.\d+)?` + // number
		`|[a-zA-Z_:][a-zA-Z0-9_:]*` + // name
		`|=~|!~|!=|==|>=|<=|[-+*/%^(){},=<>])`)
	promName     = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	promNumber   = regexp.MustCompile(`^\d`)
	promBinary   = []string{"+", "-", "*", "/", "%", "^", "==", "!=", ">", "<", ">=", "<=", "or", "and", "unless"}
	promMatchers = []string{"=", "!=", "=~", "!~"}
	promAggs     = []string{"sum", "avg", "min", "max", "count", "topk", "bottomk"}
	promFuncs    = []string{"rate", "irate", "increase", "delta", "clamp_min", "clamp_max", "abs", "vector", "histogram_quantile", "label_values"}
)

func promTokens(expr string) ([]string, error) {
	var toks []string
	for rest := strings.TrimSpace(expr); rest != ""; rest = strings.TrimSpace(rest) {
		tok := promToken.FindString(rest)
		if tok == "" {
			return nil, fmt.Errorf("cannot read %q", rest)
		}
		toks = append(toks, tok)
		rest = rest[len(tok):]
	}
	return toks, nil
}

// promParser's methods return the labels the parsed part leaves on its result,
// so that a "by" clause is checked against what reaches it.
type promParser struct {
	toks     []string
	exported map[string][]string
	metrics  int
}

func (p *promParser) peek() string {
	if len(p.toks) == 0 {
		return ""
	}
	return p.toks[0]
}

func (p *promParser) next() string {
	tok := p.peek()
	if tok != "" {
		p.toks = p.toks[1:]
	}
	return tok
}

func (p *promParser) expect(want string) error {
	if tok := p.next(); tok != want {
		return unexpectedToken(tok)
	}
	return nil
}

func unexpectedToken(tok string) error {
	if tok == "" {
		return fmt.Errorf("unexpected end of expression")
	}
	return fmt.Errorf("unexpected %q", tok)
}

// binary ignores precedence, which does not change the names or labels used.
func (p *promParser) binary() ([]string, error) {
	labels, err := p.operand()
	for err == nil && slices.Contains(promBinary, p.peek()) {
		op := p.next()
		var right []string
		right, err = p.operand()
		if op == "or" {
			labels = append(slices.Clone(labels), right...)
		}
	}
	return labels, err
}

func (p *promParser) operand() ([]string, error) {
	tok := p.next()
	switch {
	case tok == "(":
		labels, err := p.binary()
		if err != nil {
			return nil, err
		}
		return labels, p.expect(")")
	case promNumber.MatchString(tok):
		return nil, nil
	case !promName.MatchString(tok) || slices.Contains(promBinary, tok):
		return nil, unexpectedToken(tok)
	case slices.Contains(promAggs, tok) && p.peek() != "{":
		return p.aggregation(tok)
	case p.peek() == "(":
		return p.function(tok)
	}
	return p.selector(tok)
}

func (p *promParser) selector(name string) ([]string, error) {
	labels, ok := p.exported[name]
	if !ok {
		return nil, fmt.Errorf("metric %s is not exported", name)
	}
	p.metrics++
	if p.peek() == "{" {
		p.next()
		for p.peek() != "}" {
			label := p.next()
			if !promName.MatchString(label) {
				return nil, unexpectedToken(label)
			}
			if op := p.next(); !slices.Contains(promMatchers, op) {
				return nil, unexpectedToken(op)
			}
			if value := p.next(); !strings.HasPrefix(value, `"`) {
				return nil, unexpectedToken(value)
			}
			if err := hasLabel(labels, label); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if p.peek() != "," {
				break
			}
			p.next()
		}
		if err := p.expect("}"); err != nil {
			return nil, err
		}
	}
	if strings.HasPrefix(p.peek(), "[") {
		p.next()
	}
	return labels, nil
}

func (p *promParser) function(name string) ([]string, error) {
	if !slices.Contains(promFuncs, name) {
		return nil, fmt.Errorf("unsupported function %s", name)
	}
	if name == "label_values" { // Grafana's variable query, not PromQL
		p.next()
		labels, err := p.selector(p.next())
		if err != nil {
			return nil, err
		}
		if err := p.expect(","); err != nil {
			return nil, err
		}
		if err := hasLabel(labels, p.next()); err != nil {
			return nil, err
		}
		return nil, p.expect(")")
	}
	labels, err := p.args()
	if err != nil {
		return nil, err
	}
	if name == "histogram_quantile" {
		if err := hasLabel(labels, "le"); err != nil {
			return nil, err
		}
		labels = slices.DeleteFunc(slices.Clone(labels), func(l string) bool { return l == "le" })
	}
	return labels, nil
}

func (p *promParser) aggregation(name string) ([]string, error) {
	by, grouped, err := p.by()
	if err != nil {
		return nil, err
	}
	labels, err := p.args()
	if err != nil {
		return nil, err
	}
	if !grouped {
		if by, grouped, err = p.by(); err != nil {
			return nil, err
		}
	}
	for _, l := range by {
		if err := hasLabel(labels, l); err != nil {
			return nil, err
		}
	}
	if name == "topk" || name == "bottomk" { // these keep the whole series
		return labels, nil
	}
	return by, nil
}

// by reads an optional "by (label, ...)".
func (p *promParser) by() (labels []string, found bool, err error) {
	if p.peek() != "by" {
		return nil, false, nil
	}
	p.next()
	if err := p.expect("("); err != nil {
		return nil, false, err
	}
	for {
		label := p.next()
		if !promName.MatchString(label) {
			return nil, false, unexpectedToken(label)
		}
		labels = append(labels, label)
		if p.peek() != "," {
			return labels, true, p.expect(")")
		}
		p.next()
	}
}

// args reads "(expr, ...)" and returns the labels of the vector argument;
// the others are numbers, which have none.
func (p *promParser) args() ([]string, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var labels []string
	for {
		arg, err := p.binary()
		if err != nil {
			return nil, err
		}
		labels = append(labels, arg...)
		if p.peek() != "," {
			return labels, p.expect(")")
		}
		p.next()
	}
}

func hasLabel(labels []string, want string) error {
	if !slices.Contains(labels, want) {
		return fmt.Errorf("no label %q, have %v", want, labels)
	}
	return nil
}
