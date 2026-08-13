package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wirelogai/wirelog-cli/internal/client"
)

func TestLoadValidateStarter(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	if err := Validate(d); err != nil {
		t.Fatalf("validate starter: %v", err)
	}
}

func TestLoadRejectsUnknownFieldsAndMultipleDocuments(t *testing.T) {
	unknown := strings.Replace(StarterYAML, "title: Product Growth", "project_id: forbidden\ntitle: Product Growth", 1)
	_, _, err := Load(strings.NewReader(unknown))
	if err == nil || !strings.Contains(err.Error(), "field project_id not found") {
		t.Fatalf("expected unknown field error, got %v", err)
	}

	_, _, err = Load(strings.NewReader(StarterYAML + "\n---\n" + StarterYAML))
	if err == nil || !strings.Contains(err.Error(), "exactly one document") {
		t.Fatalf("expected multiple document error, got %v", err)
	}
}

func TestRenderQueryTemplate(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	got, err := RenderQueryTemplate(`* {{range.stage}} {{platform.fragment}} | count`, d, map[string]string{
		"range":    "7d",
		"platform": "web",
	})
	if err != nil {
		t.Fatalf("render query: %v", err)
	}
	want := `* | last 7d | where _platform = "web" | count`
	if got != want {
		t.Fatalf("query mismatch\nwant: %s\n got: %s", want, got)
	}
}

func TestRenderQueryTemplateDateRange(t *testing.T) {
	d, _, err := Load(strings.NewReader(`version: 1
title: Test
sections:
  - title: One
    cards:
      - id: a
        title: A
        kind: chart
        viz: line
        query: '* {{range.stage}} | count'
      - id: b
        title: B
        kind: chart
        viz: line
        query: '* | last {{range}} | count'
`))
	if err != nil {
		t.Fatalf("load dashboard: %v", err)
	}
	if gotType := d.Variables["range"].Type; gotType != VariableDateRange {
		t.Fatalf("range type = %q, want %q", gotType, VariableDateRange)
	}
	got, err := RenderQueryTemplate(d.Sections[0].Cards[0].Query, d, nil)
	if err != nil {
		t.Fatalf("render default range: %v", err)
	}
	want := `* | last 30d | count`
	if got != want {
		t.Fatalf("default range mismatch\nwant: %s\n got: %s", want, got)
	}
	got, err = RenderQueryTemplate(d.Sections[0].Cards[1].Query, d, map[string]string{"range": "custom:2026-01-01..2026-02-01"})
	if err != nil {
		t.Fatalf("render custom range: %v", err)
	}
	want = `* | from 2026-01-01 to 2026-02-01 | count`
	if got != want {
		t.Fatalf("custom range mismatch\nwant: %s\n got: %s", want, got)
	}
}

func TestDateRangeStageLastMonth(t *testing.T) {
	stage, err := dateRangeStage("last_month", time.Date(2026, time.May, 31, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("date range stage: %v", err)
	}
	want := `| from 2026-04-01 to 2026-05-01`
	if stage != want {
		t.Fatalf("stage mismatch\nwant: %s\n got: %s", want, stage)
	}
}

func TestRenderQueryTemplateInputVariable(t *testing.T) {
	d, _, err := Load(strings.NewReader(`version: 1
title: User Lookup
variables:
  subject:
    label: User
    type: input
    input: email
    required: true
    allow_domain_wildcard: true
    fragments:
      events:
        exact_field: user.email
        domain_field: user.email_domain
      users:
        exact_field: email
        domain_field: email_domain
sections:
  - title: One
    cards:
      - id: a
        title: A
        kind: table
        viz: table
        query: '* {{subject.events_fragment}} | count'
`))
	if err != nil {
		t.Fatalf("load dashboard: %v", err)
	}
	got, err := RenderQueryTemplate(d.Sections[0].Cards[0].Query, d, map[string]string{"subject": "Person@Gmail.com"})
	if err != nil {
		t.Fatalf("render exact query: %v", err)
	}
	want := `* | where user.email = "person@gmail.com" | count`
	if got != want {
		t.Fatalf("exact query mismatch\nwant: %s\n got: %s", want, got)
	}
	got, err = RenderQueryTemplate(d.Sections[0].Cards[0].Query, d, map[string]string{"subject": "*@Gmail.com"})
	if err != nil {
		t.Fatalf("render domain query: %v", err)
	}
	want = `* | where user.email_domain = "gmail.com" | count`
	if got != want {
		t.Fatalf("domain query mismatch\nwant: %s\n got: %s", want, got)
	}
	_, err = RenderQueryTemplate(d.Sections[0].Cards[0].Query, d, map[string]string{"subject": ""})
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("expected required error, got %v", err)
	}
}

func TestValidateRejectsUnknownVariable(t *testing.T) {
	src := strings.Replace(StarterYAML, "{{range.stage}}", "{{missing}}", 1)
	d, _, err := Load(strings.NewReader(src))
	if err != nil {
		t.Fatalf("load dashboard: %v", err)
	}
	err = Validate(d)
	if err == nil || !strings.Contains(err.Error(), "unknown variable") {
		t.Fatalf("expected unknown variable error, got %v", err)
	}
}

func TestResolveDynamicVariables(t *testing.T) {
	d, _, err := Load(strings.NewReader(`version: 1
title: Test
variables:
  plan:
    label: Plan
    type: select
    default: all
    query: 'signup | last 90d | count by event_properties.plan'
    value_column: plan
    label_column: plan
    fragment_template: '| where event_properties.plan = "{{value}}"'
    options:
      - label: All
        value: all
        fragment: ""
sections:
  - title: One
    cards:
      - id: a
        title: A
        kind: table
        viz: table
        query: 'signup {{plan.fragment}} | count'
`))
	if err != nil {
		t.Fatalf("load dashboard: %v", err)
	}
	fake := &fakeQueryClient{response: &client.QueryJSONResponse{
		Columns: []string{"arrayElement(event_properties, 'plan')", "count"},
		Rows: []map[string]any{
			{"arrayElement(event_properties, 'plan')": "pro", "count": 8},
			{"arrayElement(event_properties, 'plan')": "free", "count": 10},
		},
		Total: 2,
		Mode:  "aggregate",
	}}
	if err = ResolveDynamicVariables(context.Background(), fake, d); err != nil {
		t.Fatalf("resolve dynamic variables: %v", err)
	}
	opts := d.Variables["plan"].Options
	if len(opts) != 3 {
		t.Fatalf("options length = %d, want 3", len(opts))
	}
	if opts[0].Value != "all" || opts[1].Value != "free" || opts[2].Value != "pro" {
		t.Fatalf("options order = %#v, want all, free, pro", opts)
	}
	got, err := RenderQueryTemplate(d.Sections[0].Cards[0].Query, d, map[string]string{"plan": "free"})
	if err != nil {
		t.Fatalf("render query: %v", err)
	}
	want := `signup | where event_properties.plan = "free" | count`
	if got != want {
		t.Fatalf("query mismatch\nwant: %s\n got: %s", want, got)
	}
}

func TestRunAllDedupesQueries(t *testing.T) {
	d, _, err := Load(strings.NewReader(`version: 1
title: Test
sections:
  - title: One
    cards:
      - id: a
        title: A
        kind: chart
        viz: line
        query: '* | last 7d | count'
      - id: b
        title: B
        kind: chart
        viz: line
        query: '* | last 7d | count'
`))
	if err != nil {
		t.Fatalf("load dashboard: %v", err)
	}
	fake := &fakeQueryClient{}
	results, err := RunAll(context.Background(), fake, d, RunOptions{})
	if err != nil {
		t.Fatalf("run all: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results length = %d", len(results))
	}
	if got := fake.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestRunAllUsesBoundedDefaultConcurrency(t *testing.T) {
	cards := make([]Card, 20)
	for i := range cards {
		cards[i] = Card{
			ID:    fmt.Sprintf("card-%d", i),
			Title: fmt.Sprintf("Card %d", i),
			Kind:  CardChart,
			Viz:   VizLine,
			Query: fmt.Sprintf("event-%d | count", i),
		}
	}
	d := &Dashboard{Version: 1, Title: "Concurrency", Sections: []Section{{Title: "One", Cards: cards}}}
	fake := &concurrencyQueryClient{}
	_, err := RunAll(context.Background(), fake, d, RunOptions{})
	if err != nil {
		t.Fatalf("run all: %v", err)
	}
	if got := fake.maximum.Load(); got != defaultConcurrency {
		t.Fatalf("maximum concurrency = %d, want %d", got, defaultConcurrency)
	}
}

func TestDashboardAppWaterfallsLocalCards(t *testing.T) {
	source, err := assets.ReadFile("assets/app.js")
	if err != nil {
		t.Fatalf("read app: %v", err)
	}
	app := string(source)
	if !strings.Contains(app, `const maxCardsPerRun = payload.mode === "local" ? 1 : 8`) {
		t.Fatal("dashboard app does not submit one local card per request")
	}
	if !strings.Contains(app, `const maxConcurrentCardRuns = payload.mode === "local" ? 2 : 1`) {
		t.Fatal("dashboard app does not use two local waterfall lanes")
	}
	if !strings.Contains(app, `if (payload.mode === "local") {
      drainCardQueue();`) {
		t.Fatal("dashboard app does not start local cards immediately")
	}
	if !strings.Contains(app, `orderedCardIDs([...state.pendingCardIDs.keys()])`) {
		t.Fatal("dashboard app does not drain newly visible cards in layout order")
	}
	if !strings.Contains(app, "disposeCharts(body)") || !strings.Contains(app, "chartResizeObserver.unobserve(node)") {
		t.Fatal("dashboard app does not dispose replaced charts")
	}
}

func TestDashboardAppPrioritizesRequiredInputStatus(t *testing.T) {
	source, err := assets.ReadFile("assets/app.js")
	if err != nil {
		t.Fatalf("read app: %v", err)
	}
	app := string(source)
	if !strings.Contains(app, `if (missing) return "enter " + missing + " to load"`) {
		t.Fatal("dashboard cards do not prompt for the missing required input")
	}
	if !strings.Contains(app, `return missing ? "enter " + missing + " to load dashboard" : "scroll to load charts"`) {
		t.Fatal("dashboard status does not prioritize the missing required input")
	}
	if strings.Contains(app, `state.visibleCardIDs.has(card.id) ? "loading" : "scroll to load"`) {
		t.Fatal("dashboard cards still choose viewport copy before required-input copy")
	}
}

func TestRenderHTMLEscapesScriptEnd(t *testing.T) {
	d := &Dashboard{
		Version: 1,
		Title:   `bad </script><script>alert(1)</script>`,
		Sections: []Section{{
			Title: "Notes",
			Cards: []Card{{
				ID:       "note",
				Title:    "Note",
				Kind:     CardMarkdown,
				Viz:      VizMarkdown,
				Markdown: `bad </script><script>alert(1)</script>`,
			}},
		}},
	}
	html, err := RenderHTML(d, nil, ExportOptions{Mode: ExportReport})
	if err != nil {
		t.Fatalf("render html: %v", err)
	}
	if strings.Contains(string(html), `</script><script>alert(1)</script>`) {
		t.Fatalf("html contains unescaped script terminator")
	}
}

func TestInteractiveSaveDoesNotQueryAndUsesPrivateMode(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	out := t.TempDir() + "/interactive.html"
	fake := &fakeQueryClient{}
	err = SaveHTML(context.Background(), fake, d, out, ExportOptions{Mode: ExportInteractive, Token: "aat_test"})
	if err != nil {
		t.Fatalf("save html: %v", err)
	}
	if got := fake.calls.Load(); got != 0 {
		t.Fatalf("interactive export called QueryJSON %d times", got)
	}
	requirePrivateFile(t, out)
}

func TestInteractiveSaveReplacesPermissiveFileWithPrivateMode(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	out := t.TempDir() + "/interactive.html"
	err = os.WriteFile(out, []byte("old"), 0o644)
	if err != nil {
		t.Fatalf("seed output: %v", err)
	}
	err = os.Chmod(out, 0o644)
	if err != nil {
		t.Fatalf("set seed permissions: %v", err)
	}

	err = SaveHTML(context.Background(), nil, d, out, ExportOptions{Mode: ExportInteractive, Token: "aat_private"})
	if err != nil {
		t.Fatalf("replace interactive html: %v", err)
	}
	requirePrivateFile(t, out)
}

func TestInteractiveSaveReplacesSymlinkWithoutChangingTarget(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	dir := t.TempDir()
	victim := dir + "/victim.txt"
	out := dir + "/interactive.html"
	err = os.WriteFile(victim, []byte("leave me alone"), 0o644)
	if err != nil {
		t.Fatalf("seed victim: %v", err)
	}
	err = os.Symlink(victim, out)
	if err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	err = SaveHTML(context.Background(), nil, d, out, ExportOptions{Mode: ExportInteractive, Token: "aat_private"})
	if err != nil {
		t.Fatalf("replace symlink: %v", err)
	}
	victimData, err := os.ReadFile(victim)
	if err != nil {
		t.Fatalf("read victim: %v", err)
	}
	if string(victimData) != "leave me alone" {
		t.Fatalf("victim changed: %q", victimData)
	}
	info, err := os.Lstat(out)
	if err != nil {
		t.Fatalf("lstat output: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("output mode = %v, want a regular file", info.Mode())
	}
	requirePrivateFile(t, out)
}

func TestReportSaveUsesPublicModeWhenReplacingFile(t *testing.T) {
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	out := t.TempDir() + "/report.html"
	err = os.WriteFile(out, []byte("old"), 0o600)
	if err != nil {
		t.Fatalf("seed output: %v", err)
	}
	fake := &fakeQueryClient{}
	err = SaveHTML(context.Background(), fake, d, out, ExportOptions{Mode: ExportReport})
	if err != nil {
		t.Fatalf("replace report html: %v", err)
	}
	requirePublicFile(t, out)
}

func TestServerSecurity(t *testing.T) {
	server := newTestServer(t)
	tests := []struct {
		name   string
		token  string
		host   string
		origin string
		want   int
	}{
		{
			name: "missing token",
			host: "127.0.0.1:7331",
			want: http.StatusForbidden,
		},
		{
			name:   "foreign origin",
			token:  server.Token,
			host:   "127.0.0.1:7331",
			origin: "http://evil.example.com",
			want:   http.StatusForbidden,
		},
		{
			name:  "non-loopback host",
			token: server.Token,
			host:  "evil.example.com:7331",
			want:  http.StatusForbidden,
		},
		{
			name:   "happy path",
			token:  server.Token,
			host:   "127.0.0.1:7331",
			origin: "http://127.0.0.1:7331",
			want:   http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/dashboard", nil)
			req.Host = tt.host
			if tt.token != "" {
				req.Header.Set("X-WireLog-Dashboard-Token", tt.token)
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestServerRejectsStaleETag(t *testing.T) {
	server := newTestServer(t)
	body, err := json.Marshal(saveRequest{Raw: StarterYAML, ETag: "stale"})
	if err != nil {
		t.Fatalf("marshal save request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/dashboard", strings.NewReader(string(body)))
	req.Host = "127.0.0.1:7331"
	req.Header.Set("X-WireLog-Dashboard-Token", server.Token)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusConflict)
	}
}

func TestDiscoverDashboardFilesDirectory(t *testing.T) {
	dir := t.TempDir()
	first := strings.Replace(StarterYAML, "title: Product Growth", "title: Alpha", 1)
	first = strings.Replace(first, "order: 10", "order: 20", 1)
	second := strings.Replace(StarterYAML, "title: Product Growth", "title: Beta", 1)
	second = strings.Replace(second, "order: 10", "order: 5", 1)
	if err := WriteNewFile(dir+"/alpha.yaml", []byte(first), false); err != nil {
		t.Fatalf("write first dashboard: %v", err)
	}
	if err := WriteNewFile(dir+"/beta.yml", []byte(second), false); err != nil {
		t.Fatalf("write second dashboard: %v", err)
	}
	refs, err := DiscoverDashboardFiles(dir)
	if err != nil {
		t.Fatalf("discover dashboards: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("refs length = %d, want 2", len(refs))
	}
	if refs[0].ID != "beta.yml" || refs[0].Title != "Beta" || refs[0].Order != 5 {
		t.Fatalf("first ref = %#v", refs[0])
	}
	if refs[1].ID != "alpha.yaml" || refs[1].Title != "Alpha" || refs[1].Order != 20 {
		t.Fatalf("second ref = %#v", refs[1])
	}
}

func TestServerDashboardRoutes(t *testing.T) {
	dir := t.TempDir()
	alpha := strings.Replace(StarterYAML, "title: Product Growth", "title: Alpha", 1)
	alpha = strings.Replace(alpha, "order: 10", "order: 20", 1)
	beta := strings.Replace(StarterYAML, "title: Product Growth", "title: Beta", 1)
	beta = strings.Replace(beta, "order: 10", "order: 5", 1)
	if err := WriteNewFile(dir+"/alpha.yaml", []byte(alpha), false); err != nil {
		t.Fatalf("write alpha dashboard: %v", err)
	}
	if err := WriteNewFile(dir+"/beta.yml", []byte(beta), false); err != nil {
		t.Fatalf("write beta dashboard: %v", err)
	}
	server, err := NewServer(dir, "http://example.test", &fakeQueryClient{})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	tests := []struct {
		path        string
		wantStatus  int
		wantPayload string
	}{
		{path: "/", wantStatus: http.StatusOK, wantPayload: `"dashboard_id":"beta.yml"`},
		{path: "/dashboard/beta.yml", wantStatus: http.StatusOK, wantPayload: `"dashboard_id":"beta.yml"`},
		{path: "/dashboard/beta", wantStatus: http.StatusOK, wantPayload: `"dashboard_id":"beta.yml"`},
		{path: "/dashboard/missing", wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Host = "127.0.0.1:7331"
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), server.Token) {
				t.Fatalf("without the printed address: status = %d", rec.Code)
			}

			opened := httptest.NewRequest(http.MethodGet, tt.path+"?token="+server.Token, nil)
			opened.Host = req.Host
			rec = httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, opened)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tt.path {
				t.Fatalf("printed address: status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
			}
			req.AddCookie(rec.Result().Cookies()[0])
			rec = httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantPayload != "" && !strings.Contains(rec.Body.String(), tt.wantPayload) {
				t.Fatalf("response missing %s", tt.wantPayload)
			}
		})
	}
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	d, _, err := Load(strings.NewReader(StarterYAML))
	if err != nil {
		t.Fatalf("load starter: %v", err)
	}
	raw, err := Marshal(d)
	if err != nil {
		t.Fatalf("marshal starter: %v", err)
	}
	file := t.TempDir() + "/dashboard.yaml"
	if err := WriteNewFile(file, raw, false); err != nil {
		t.Fatalf("write dashboard: %v", err)
	}
	server, err := NewServer(file, "http://example.test", &fakeQueryClient{})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return server
}

type fakeQueryClient struct {
	calls    atomic.Int64
	response *client.QueryJSONResponse
}

type concurrencyQueryClient struct {
	current atomic.Int64
	maximum atomic.Int64
}

func (c *concurrencyQueryClient) QueryJSON(_ context.Context, _ string, _, _ int) (*client.QueryJSONResponse, error) {
	current := c.current.Add(1)
	defer c.current.Add(-1)
	for {
		maximum := c.maximum.Load()
		if current <= maximum || c.maximum.CompareAndSwap(maximum, current) {
			break
		}
	}
	time.Sleep(10 * time.Millisecond)
	return &client.QueryJSONResponse{Columns: []string{"count"}, Rows: []map[string]any{{"count": 1}}}, nil
}

func (f *fakeQueryClient) QueryJSON(_ context.Context, _ string, _, _ int) (*client.QueryJSONResponse, error) {
	f.calls.Add(1)
	if f.response != nil {
		return f.response, nil
	}
	return &client.QueryJSONResponse{
		Columns: []string{"day", "count"},
		Rows: []map[string]any{
			{"day": "2026-05-01", "count": 10},
		},
		Total:     1,
		ElapsedMS: 2,
		Mode:      "aggregate",
	}, nil
}

// One visitor could otherwise stop every use of a dashboard with one event.
func TestDynamicVariableSkipsUnsafeValues(t *testing.T) {
	options := variableOptionsFromResponse(
		Variable{FragmentTemplate: `| where page = "{{value}}"`},
		&QueryResponse{Columns: []string{"page"}, Rows: []map[string]any{{"page": "/pricing?ref=1"}, {"page": `" or "1" = "1`}, {"page": "/docs"}}},
	)
	if len(options) != 1 || options[0].Fragment != `| where page = "/docs"` {
		t.Fatalf("options = %+v", options)
	}
}

func TestLoadRejectsAnchors(t *testing.T) {
	_, _, err := Load(strings.NewReader("version: 1\ntitle: &t Growth\nsections: []\n"))
	if err == nil {
		t.Fatal("an anchor was accepted")
	}
}
