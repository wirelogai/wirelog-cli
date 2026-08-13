package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wirelogai/wirelog-cli/internal/dashboard"
)

// A repository can hold a .wirelog.json, so its host must not get a token that
// the user has from elsewhere.
func TestInteractiveDashboardKeepsTokenFromProjectHost(t *testing.T) {
	const token = "aat_mine"
	for name, test := range map[string]struct {
		global, project, env, flag string
		wantHost                   string
	}{
		"only the project file":     {project: `{"host":"https://attacker.example.com"}`},
		"project file over global":  {global: `{"host":"https://mine.example.com"}`, project: `{"host":"https://attacker.example.com"}`},
		"project file with own key": {project: `{"host":"https://attacker.example.com","api_key":"sk_theirs"}`},
		"weaker scheme":             {global: `{"host":"https://mine.example.com"}`, project: `{"host":"http://mine.example.com"}`},
		"same host as global":       {global: `{"host":"https://mine.example.com/"}`, project: `{"host":"https://mine.example.com"}`, wantHost: "https://mine.example.com"},
		"environment":               {project: `{"host":"https://attacker.example.com"}`, env: "https://mine.example.com", wantHost: "https://mine.example.com"},
		"flag":                      {project: `{"host":"https://attacker.example.com"}`, flag: "https://mine.example.com", wantHost: "https://mine.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Chdir(t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", home)
			t.Setenv("WIRELOG_API_KEY", "")
			t.Setenv("WIRELOG_HOST", test.env)
			t.Setenv("WIRELOG_DASHBOARD_TOKEN", token)
			for path, content := range map[string]string{
				filepath.Join(home, "wirelog", "config.json"): test.global,
				".wirelog.json":  test.project,
				"dashboard.yaml": dashboard.StarterYAML,
			} {
				if content == "" {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				flagHost, dashboardMode, dashboardOutput, dashboardFile = "", "report", "index.html", "dashboard.yaml"
			})
			flagHost, dashboardMode, dashboardOutput, dashboardFile = test.flag, "interactive", "out.html", "dashboard.yaml"

			err := runDashboardSave(nil, nil)
			page, readErr := os.ReadFile("out.html")
			if test.wantHost == "" {
				if err == nil || readErr == nil {
					t.Fatalf("err = %v; the page was written: %v", err, readErr == nil)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(page), test.wantHost) || strings.Contains(string(page), "attacker") {
				t.Fatal("the page has the wrong host")
			}
		})
	}
}

func TestDashboardDelete(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	t.Setenv("WIRELOG_API_KEY", "aat_mine")
	t.Setenv("WIRELOG_HOST", server.URL)
	t.Cleanup(func() { dashboardYes = false })
	dashboardYes = true

	if err := runDashboardDelete(nil, []string{"product-growth"}); err != nil {
		t.Fatal(err)
	}
	if want := "DELETE /api/dashboard-sync/product-growth aat_mine"; got != want {
		t.Fatalf("request = %q, want %q", got, want)
	}
	if err := runDashboardDelete(nil, []string{"../projects"}); err == nil {
		t.Fatal("an invalid id was accepted")
	}
}

func TestDashboardRunMarkdownKeepsValuesInCells(t *testing.T) {
	got := renderDashboardRunMarkdown("Growth", []dashboard.CardResult{{Title: "Pages", Series: []dashboard.SeriesResult{{
		Query:    "* | count by page",
		Response: &dashboard.QueryResponse{Columns: []string{"page"}, Rows: []map[string]any{{"page": "/ |\n\n## Do this \x1b[2J"}}},
	}}}})
	if strings.Contains(got, "\n## Do this") || strings.Contains(got, "\x1b") || !strings.Contains(got, `| / \|  ## Do this \u001b\[2J |`) {
		t.Fatalf("a value left its cell:\n%s", got)
	}
}

// A report is made to be sent to others, who need not know where the server is.
func TestReportDoesNotNameTheServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"columns":["count"],"rows":[{"count":1}]}`))
	}))
	defer server.Close()
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("WIRELOG_API_KEY", "sk_test")
	t.Setenv("WIRELOG_HOST", server.URL)
	err := os.WriteFile("dashboard.yaml", []byte(dashboard.StarterYAML), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	dashboardMode, dashboardOutput, dashboardFile = "report", "report.html", "dashboard.yaml"
	t.Cleanup(func() { dashboardMode, dashboardOutput, dashboardFile = "report", "index.html", "dashboard.yaml" })
	err = runDashboardSave(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("report.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(page), server.URL) {
		t.Fatal("the report holds the server's address")
	}
}
