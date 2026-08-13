package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wirelogai/wirelog-cli/internal/output"
)

const (
	dynamicVariableCacheTTL = 30 * time.Second
	maxRequestBytes         = 4 << 20
)

// Server serves a local editable dashboard.
type Server struct {
	FilePath      string
	Dashboards    []DashboardRef
	Client        QueryClient
	Host          string
	Token         string
	variableMu    sync.Mutex
	variableCache map[string]variableCacheEntry
	queryCache    *dashboardQueryCache
}

type variableCacheEntry struct {
	ETag      string
	Variables map[string]Variable
	ExpiresAt time.Time
}

type dashboardResponse struct {
	Dashboard   *Dashboard     `json:"dashboard"`
	Dashboards  []DashboardRef `json:"dashboards"`
	DashboardID string         `json:"dashboard_id"`
	Raw         string         `json:"raw"`
	ETag        string         `json:"etag"`
}

type saveRequest struct {
	Raw  string `json:"raw"`
	ETag string `json:"etag"`
}

type runRequest struct {
	DashboardID string            `json:"dashboard_id"`
	Variables   map[string]string `json:"variables"`
	CardIDs     []string          `json:"card_ids"`
	Force       bool              `json:"force"`
	RefreshID   string            `json:"refresh_id"`
}

// NewServer creates a dashboard server.
func NewServer(filePath, host string, qc QueryClient) (*Server, error) {
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	refs, err := DiscoverDashboardFiles(filePath)
	if err != nil {
		return nil, err
	}
	if host == "" {
		host = "http://127.0.0.1"
	}
	return &Server{
		FilePath:      filePath,
		Dashboards:    refs,
		Host:          host,
		Client:        qc,
		Token:         token,
		variableCache: make(map[string]variableCacheEntry),
		queryCache:    newDashboardQueryCache(),
	}, nil
}

// Handler returns the local dashboard HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/dashboard", s.secure(s.handleDashboard))
	mux.HandleFunc("/api/run", s.secure(s.handleRun))
	mux.HandleFunc("/api/export", s.secure(s.handleExport))
	return s.logRequests(s.hostGuard(mux))
}

// ListenAndServe serves the dashboard on addr until ctx is canceled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	server := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errs := make(chan error, 1)
	go func() {
		err := server.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs <- err
			return
		}
		errs <- nil
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := server.Shutdown(shutdownCtx)
		if err != nil {
			return fmt.Errorf("shutdown dashboard server: %w", err)
		}
		return ctx.Err()
	case err := <-errs:
		return err
	}
}

// URL returns the address that opens the dashboard in a browser. Without its token
// the page is refused, because it holds the token that runs queries and saves files,
// and other users of this computer can reach the port too.
func (s *Server) URL(addr string) string {
	return "http://" + addr + "/?token=" + s.Token
}

// authorizePage reports whether to show the page. The token arrives in the URL once
// and moves to a cookie. Cookies ignore the port, so each server names its own.
func (s *Server) authorizePage(w http.ResponseWriter, r *http.Request) bool {
	name := "wirelog_dashboard_" + s.Token[:8]
	if s.validToken(r.URL.Query().Get("token")) {
		http.SetCookie(w, &http.Cookie{Name: name, Value: s.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, (&url.URL{Path: r.URL.Path}).String(), http.StatusSeeOther)
		return false
	}
	cookie, err := r.Cookie(name)
	if err != nil || !s.validToken(cookie.Value) {
		http.Error(w, "open the address that wl dashboard view printed", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) validToken(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.Token)) == 1
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if !s.authorizePage(w, r) {
		return
	}
	id, ok := dashboardIDFromPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ref, err := s.dashboardRef(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	d, raw, err := s.loadDashboard(ref.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	html, err := RenderHTML(d, nil, ExportOptions{
		Mode:         ExportLocal,
		Host:         s.Host,
		SessionToken: s.Token,
		Dashboards:   s.Dashboards,
		DashboardID:  ref.ID,
		Raw:          string(raw),
		ETag:         FileETag(raw),
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(html)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ref, err := s.dashboardRef(r.URL.Query().Get("id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		d, raw, err := s.loadDashboard(ref.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err = s.resolveDynamicVariables(r.Context(), ref.ID, raw, d); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, dashboardResponse{
			Dashboard:   d,
			Dashboards:  s.Dashboards,
			DashboardID: ref.ID,
			Raw:         string(raw),
			ETag:        FileETag(raw),
		})
	case http.MethodPut:
		ref, err := s.dashboardRef(r.URL.Query().Get("id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		var req saveRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		d, _, err := Load(strings.NewReader(req.Raw))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err = Validate(d); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		err = SaveAtomic(ref.Path, []byte(req.Raw), req.ETag)
		if err != nil {
			if errors.Is(err, ErrETagMismatch) {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"etag": FileETag([]byte(req.Raw))})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req runRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.RefreshID) > 64 {
		http.Error(w, "refresh_id is too long", http.StatusBadRequest)
		return
	}
	ref, err := s.dashboardRef(req.DashboardID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d, raw, err := s.loadDashboard(ref.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err = s.resolveDynamicVariables(r.Context(), ref.ID, raw, d); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cardIDs := make(map[string]struct{}, len(req.CardIDs))
	for _, id := range req.CardIDs {
		cardIDs[id] = struct{}{}
	}
	queryClient := &cachedQueryClient{
		base:      s.Client,
		cache:     s.queryCache,
		ttl:       dashboardQueryCacheTTL(d.Refresh),
		force:     req.Force,
		refreshID: req.RefreshID,
	}
	results, err := RunAll(r.Context(), queryClient, d, RunOptions{Variables: req.Variables, CardIDs: cardIDs})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.logRun(ref.ID, results, time.Since(started))
	writeJSON(w, map[string]any{"results": results})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d, raw, err := s.loadDashboard("")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err = s.resolveDynamicVariables(r.Context(), "", raw, d); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Exports run once and should always reflect current data, so they intentionally bypass the local view cache.
	results, err := RunAll(r.Context(), s.Client, d, RunOptions{})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	html, err := RenderHTML(d, results, ExportOptions{Mode: ExportReport})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(html)
}

func (s *Server) loadDashboard(id string) (*Dashboard, []byte, error) {
	ref, err := s.dashboardRef(id)
	if err != nil {
		return nil, nil, err
	}
	d, raw, err := LoadFile(ref.Path)
	if err != nil {
		return nil, nil, err
	}
	if err = Validate(d); err != nil {
		return nil, nil, err
	}
	return d, raw, nil
}

func (s *Server) resolveDynamicVariables(ctx context.Context, dashboardID string, raw []byte, d *Dashboard) error {
	if !hasDynamicVariables(d) {
		return Validate(d)
	}
	if dashboardID == "" {
		if ref, err := s.dashboardRef(""); err == nil {
			dashboardID = ref.ID
		}
	}
	etag := FileETag(raw)
	now := time.Now()
	s.variableMu.Lock()
	if entry, ok := s.variableCache[dashboardID]; ok && entry.ETag == etag && now.Before(entry.ExpiresAt) {
		d.Variables = cloneVariables(entry.Variables)
		s.variableMu.Unlock()
		return Validate(d)
	}
	s.variableMu.Unlock()

	if err := ResolveDynamicVariables(ctx, s.Client, d); err != nil {
		return err
	}

	s.variableMu.Lock()
	s.variableCache[dashboardID] = variableCacheEntry{
		ETag:      etag,
		Variables: cloneVariables(d.Variables),
		ExpiresAt: now.Add(dynamicVariableCacheTTL),
	}
	s.variableMu.Unlock()
	return nil
}

func hasDynamicVariables(d *Dashboard) bool {
	if d == nil {
		return false
	}
	for _, variable := range d.Variables {
		if strings.TrimSpace(variable.Query) != "" {
			return true
		}
	}
	return false
}

func cloneVariables(in map[string]Variable) map[string]Variable {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]Variable, len(in))
	for name, variable := range in {
		variable.Options = append([]VariableOption(nil), variable.Options...)
		out[name] = variable
	}
	return out
}

func (s *Server) dashboardRef(id string) (DashboardRef, error) {
	if len(s.Dashboards) == 0 {
		return DashboardRef{}, fmt.Errorf("no dashboards configured")
	}
	id = cleanDashboardID(id)
	if id == "" {
		return s.Dashboards[0], nil
	}
	for _, ref := range s.Dashboards {
		if ref.ID == id {
			return ref, nil
		}
	}
	var matches []DashboardRef
	for _, ref := range s.Dashboards {
		if dashboardSlug(ref.ID) == id {
			matches = append(matches, ref)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return DashboardRef{}, fmt.Errorf("dashboard %q is ambiguous; use the full file name", id)
	}
	return DashboardRef{}, fmt.Errorf("dashboard %q not found", id)
}

func dashboardIDFromPath(path string) (string, bool) {
	switch {
	case path == "/" || path == "":
		return "", true
	case path == "/dashboard" || path == "/dashboard/":
		return "", true
	case strings.HasPrefix(path, "/dashboard/"):
		id, err := url.PathUnescape(strings.TrimPrefix(path, "/dashboard/"))
		if err != nil {
			return "", false
		}
		return cleanDashboardID(id), true
	default:
		return "", false
	}
}

func cleanDashboardID(id string) string {
	return strings.Trim(strings.TrimSpace(id), "/")
}

func dashboardSlug(id string) string {
	ext := strings.ToLower(filepath.Ext(id))
	if ext == ".yaml" || ext == ".yml" {
		return strings.TrimSuffix(id, filepath.Ext(id))
	}
	return id
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &loggingResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		fmt.Fprintf(os.Stderr, "dashboard request method=%s path=%s status=%d bytes=%d duration=%s\n",
			output.EscapeTerminal(r.Method),
			output.EscapeTerminal(r.URL.Path),
			rec.status,
			rec.bytes,
			time.Since(started).Round(time.Millisecond),
		)
	})
}

type loggingResponseWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *loggingResponseWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *loggingResponseWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (s *Server) logRun(dashboardID string, results []CardResult, elapsed time.Duration) {
	cards := len(results)
	seriesCount := 0
	rowCount := 0
	errorCount := 0
	for _, result := range results {
		if result.Error != "" {
			errorCount++
		}
		for _, series := range result.Series {
			seriesCount++
			if series.Error != "" {
				errorCount++
			}
			if series.Response != nil {
				rowCount += len(series.Response.Rows)
			}
		}
	}
	fmt.Fprintf(os.Stderr, "dashboard run dashboard=%s cards=%d series=%d rows=%d errors=%d duration=%s\n",
		output.EscapeTerminal(dashboardID),
		cards,
		seriesCount,
		rowCount,
		errorCount,
		elapsed.Round(time.Millisecond),
	)
}

func (s *Server) secure(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r.Header.Get("X-WireLog-Dashboard-Token")) {
			http.Error(w, "dashboard token required", http.StatusForbidden)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && origin != localOrigin(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		referer := r.Header.Get("Referer")
		if referer != "" && !strings.HasPrefix(referer, localOrigin(r)+"/") {
			http.Error(w, "referer not allowed", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && host != "127.0.0.1" && host != "[::1]" && host != "::1" {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		next.ServeHTTP(w, r)
	})
}

func localOrigin(r *http.Request) string {
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return scheme + r.Host
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dest any) bool {
	defer func() {
		_ = r.Body.Close()
	}()
	err := json.NewDecoder(r.Body).Decode(dest)
	if err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	err := json.NewEncoder(w).Encode(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func randomToken() (string, error) {
	var b [32]byte
	_, err := rand.Read(b[:])
	if err != nil {
		return "", fmt.Errorf("generate dashboard token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// FirstFreeAddr returns a loopback address with an OS-assigned free port.
func FirstFreeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen on loopback: %w", err)
	}
	defer func() {
		_ = l.Close()
	}()
	return l.Addr().String(), nil
}

// WriteNewFile writes data to path unless it exists and force is false.
func WriteNewFile(path string, data []byte, force bool) error {
	if path == "-" {
		_, err := os.Stdout.Write(data)
		if err != nil {
			return fmt.Errorf("write stdout: %w", err)
		}
		return nil
	}
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists; use --force to overwrite", path)
		}
	}
	err := os.WriteFile(path, data, 0o644)
	if err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	return nil
}
