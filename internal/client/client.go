// Package client provides a thin HTTP client for the WireLog API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	maxRetries     = 3
	baseRetryDelay = 500 * time.Millisecond
	maxRetryDelay  = 30 * time.Second
	maxErrorBody   = 64 << 10
	maxAnswer      = 64 << 20 // a query's answer has at most 10 MB
)

var (
	errCrossOriginRedirect = errors.New("refusing to forward API credentials across origins")
	errAnswerTooLarge      = errors.New("the answer is larger than 64 MB")
	errTooManyRedirects    = errors.New("stopped after 10 redirects")
)

// Client is a synchronous HTTP client for the WireLog API.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	UserAgent  string
	// AccessClientID and AccessClientSecret are a Cloudflare Access service token.
	// Requests that carry the API key send it too.
	AccessClientID     string
	AccessClientSecret string
}

// New creates a new Client.
func New(baseURL, apiKey, version string, timeout time.Duration) *Client {
	return &Client{
		BaseURL: baseURL,
		APIKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout:       timeout,
			CheckRedirect: checkRedirect,
		},
		UserAgent: "wl/" + version,
	}
}

// --- Request/Response types ---

// TrackEvent is a single event for the track endpoint.
type TrackEvent struct {
	EventType       string         `json:"event_type"`
	UserID          string         `json:"user_id,omitempty"`
	DeviceID        string         `json:"device_id,omitempty"`
	SessionID       string         `json:"session_id,omitempty"`
	Time            string         `json:"time,omitempty"`
	EventProperties map[string]any `json:"event_properties,omitempty"`
	UserProperties  map[string]any `json:"user_properties,omitempty"`
	InsertID        string         `json:"insert_id,omitempty"`
	Origin          string         `json:"origin,omitempty"`
}

// TrackRequest is the request body for POST /track.
type TrackRequest struct {
	Events []TrackEvent `json:"events"`
}

// TrackResponse is the response from POST /track.
type TrackResponse struct {
	Accepted int `json:"accepted"`
}

// IdentifyParams is the request body for POST /identify.
type IdentifyParams struct {
	UserID          string           `json:"user_id"`
	DeviceID        string           `json:"device_id,omitempty"`
	UserProperties  map[string]any   `json:"user_properties,omitempty"`
	UserPropertyOps *UserPropertyOps `json:"user_property_ops,omitempty"`
}

// UserPropertyOps holds structured property operations for identify.
type UserPropertyOps struct {
	Set     map[string]any     `json:"$set,omitempty"`
	SetOnce map[string]any     `json:"$set_once,omitempty"`
	Add     map[string]float64 `json:"$add,omitempty"`
	Unset   []string           `json:"$unset,omitempty"`
}

// IdentifyResponse is the response from POST /identify.
type IdentifyResponse struct {
	OK bool `json:"ok"`
}

// Project represents a project from the admin API.
type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
	CreatedAt string `json:"created_at"`
}

// UsageRow is a single day of usage data.
type UsageRow struct {
	Date           string `json:"date"`
	EventsIngested int64  `json:"events_ingested"`
	EventsStored   int64  `json:"events_stored"`
	QueriesRun     int64  `json:"queries_run"`
}

// HealthStatus holds the result of health checks.
type HealthStatus struct {
	Healthy bool   `json:"healthy"`
	Health  string `json:"health"`
	Ready   string `json:"ready"`
}

// QueryJSONResponse is the structured response returned by /query in JSON mode.
type QueryJSONResponse struct {
	Columns     []string         `json:"columns"`
	Rows        []map[string]any `json:"rows"`
	Total       int              `json:"total"`
	ElapsedMS   int64            `json:"elapsed_ms"`
	RowsScanned int64            `json:"rows_scanned"`
	Period      string           `json:"period"`
	Mode        string           `json:"mode"`
	Metadata    map[string]any   `json:"metadata,omitempty"`
}

// DashboardSummary is the current server version of a synced dashboard.
type DashboardSummary struct {
	ID         string `json:"id"`
	Key        string `json:"key"`
	Title      string `json:"title"`
	Visibility string `json:"visibility"`
	Checksum   string `json:"checksum"`
	Version    int    `json:"version"`
}

// DashboardSyncResponse reports the current dashboard and whether a new version was created.
type DashboardSyncResponse struct {
	Dashboard       DashboardSummary `json:"dashboard"`
	Changed         bool             `json:"changed"`
	MetadataChanged bool             `json:"metadata_changed"`
}

// --- API methods ---

// SyncDashboard validates and syncs dashboard YAML into the API key's project.
func (c *Client) SyncDashboard(ctx context.Context, dashboardID, sourceYAML, visibility string) (*DashboardSyncResponse, error) {
	body := map[string]string{"source_yaml": sourceYAML}
	if visibility != "" {
		body["visibility"] = visibility
	}
	var result DashboardSyncResponse
	err := c.DoJSON(ctx, http.MethodPut, "/api/dashboard-sync/"+url.PathEscape(dashboardID), body, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// DeleteDashboard deletes a dashboard and its versions from the API key's project.
func (c *Client) DeleteDashboard(ctx context.Context, dashboardID string) error {
	resp, err := c.doWithRetry(ctx, http.MethodDelete, "/api/dashboard-sync/"+url.PathEscape(dashboardID), nil)
	if err != nil {
		return err
	}
	closeBody(resp)
	return nil
}

// Query sends a DSL query and returns the raw response body.
func (c *Client) Query(ctx context.Context, q, format string, limit, offset int) ([]byte, string, error) {
	body := map[string]any{"q": q}
	if format != "" {
		body["format"] = format
	}
	if limit > 0 {
		body["limit"] = limit
	}
	if offset > 0 {
		body["offset"] = offset
	}

	resp, err := c.doQueryWithRetry(ctx, http.MethodPost, "/query", body)
	if err != nil {
		return nil, "", err
	}
	defer closeBody(resp)

	data, err := io.ReadAll(limited(resp.Body))
	if err != nil {
		return nil, "", fmt.Errorf("read response: %w", err)
	}

	ct := resp.Header.Get("Content-Type")
	return data, ct, nil
}

// QueryJSON sends a DSL query and decodes the JSON response.
func (c *Client) QueryJSON(ctx context.Context, q string, limit, offset int) (*QueryJSONResponse, error) {
	body := map[string]any{
		"q":      q,
		"format": "json",
	}
	if limit > 0 {
		body["limit"] = limit
	}
	if offset > 0 {
		body["offset"] = offset
	}

	resp, err := c.doQueryWithRetry(ctx, http.MethodPost, "/query", body)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var result QueryJSONResponse
	err = json.NewDecoder(limited(resp.Body)).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("decode query response: %w", err)
	}
	return &result, nil
}

// Track sends one or more events. Auto-generates insert_id when missing.
func (c *Client) Track(ctx context.Context, events []TrackEvent) (*TrackResponse, error) {
	for i := range events {
		if events[i].InsertID == "" {
			events[i].InsertID = uuid.New().String()
		}
	}

	req := TrackRequest{Events: events}

	resp, err := c.doWithRetry(ctx, http.MethodPost, "/track", req)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var result TrackResponse
	err = json.NewDecoder(limited(resp.Body)).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// Identify sends an identify call.
func (c *Client) Identify(ctx context.Context, params IdentifyParams) error {
	resp, err := c.doWithRetry(ctx, http.MethodPost, "/identify", params)
	if err != nil {
		return err
	}
	closeBody(resp)
	return nil
}

// ListProjects lists all projects (admin API).
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	resp, err := c.doWithRetry(ctx, http.MethodGet, "/api/admin/projects", nil)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var projects []Project
	err = json.NewDecoder(limited(resp.Body)).Decode(&projects)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return projects, nil
}

// CreateProject creates a new project (admin API).
func (c *Client) CreateProject(ctx context.Context, name string) (*Project, error) {
	resp, err := c.doWithRetry(ctx, http.MethodPost, "/api/admin/projects", map[string]string{"name": name})
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var project Project
	err = json.NewDecoder(limited(resp.Body)).Decode(&project)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &project, nil
}

// GetProject gets a project by ID (admin API).
func (c *Client) GetProject(ctx context.Context, projectID string) (*Project, error) {
	resp, err := c.doWithRetry(ctx, http.MethodGet, "/api/admin/projects/"+url.PathEscape(projectID), nil)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var project Project
	err = json.NewDecoder(limited(resp.Body)).Decode(&project)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &project, nil
}

// DeleteProject deletes a project (admin API). Requires name confirmation.
func (c *Client) DeleteProject(ctx context.Context, projectID, projectName string) error {
	body := map[string]string{
		"project_name":         projectName,
		"project_name_confirm": projectName,
	}
	resp, err := c.doWithRetry(ctx, http.MethodDelete, "/api/admin/projects/"+url.PathEscape(projectID), body)
	if err != nil {
		return err
	}
	closeBody(resp)
	return nil
}

// RotateSecretKey rotates the secret key for a project (admin API).
func (c *Client) RotateSecretKey(ctx context.Context, projectID string) (*Project, error) {
	resp, err := c.doWithRetry(ctx, http.MethodPost, "/api/admin/projects/"+url.PathEscape(projectID)+"/rotate-secret-key", nil)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var project Project
	err = json.NewDecoder(limited(resp.Body)).Decode(&project)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &project, nil
}

// GetProjectUsage gets usage stats for a project (admin API).
func (c *Client) GetProjectUsage(ctx context.Context, projectID, from, to string) ([]UsageRow, error) {
	path := "/api/admin/projects/" + url.PathEscape(projectID) + "/usage"
	sep := "?"
	if from != "" {
		path += sep + "from=" + url.QueryEscape(from)
		sep = "&"
	}
	if to != "" {
		path += sep + "to=" + url.QueryEscape(to)
	}

	resp, err := c.doWithRetry(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var rows []UsageRow
	err = json.NewDecoder(limited(resp.Body)).Decode(&rows)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return rows, nil
}

// GDPRExport streams a user's data as NDJSON (returns the response body reader).
func (c *Client) GDPRExport(ctx context.Context, userID string) (io.ReadCloser, error) {
	resp, err := c.doWithRetry(ctx, http.MethodGet, "/api/gdpr/users/"+url.PathEscape(userID)+"/export", nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// GDPRDeleteResponse says what an erasure did.
type GDPRDeleteResponse struct {
	// Status is "deleted", "nothing_found", or "waiting_for_bucket".
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	// Count is how many events, devices, and profiles were removed.
	Count uint64 `json:"count"`
}

// GDPRDelete deletes all data for a user.
func (c *Client) GDPRDelete(ctx context.Context, userID string) (*GDPRDeleteResponse, error) {
	var result GDPRDeleteResponse
	err := c.DoJSON(ctx, http.MethodDelete, "/api/gdpr/users/"+url.PathEscape(userID), nil, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// Health checks both /healthz and /readyz.
func (c *Client) Health(ctx context.Context) (*HealthStatus, error) {
	status := &HealthStatus{}

	healthResp, err := c.doRawNoAuth(ctx, http.MethodGet, "/healthz", nil)
	if err != nil {
		status.Health = "unreachable"
		return status, nil //nolint:nilerr // partial status is valid
	}
	healthBody, _ := io.ReadAll(io.LimitReader(healthResp.Body, maxErrorBody))
	closeBody(healthResp)
	status.Health = string(healthBody)

	readyResp, err := c.doRawNoAuth(ctx, http.MethodGet, "/readyz", nil)
	if err != nil {
		status.Ready = "unreachable"
		return status, nil //nolint:nilerr // partial status is valid
	}
	readyBody, _ := io.ReadAll(io.LimitReader(readyResp.Body, maxErrorBody))
	closeBody(readyResp)
	status.Ready = string(readyBody)

	status.Healthy = status.Health == "ok" && status.Ready == "ready"
	return status, nil
}

// --- HTTP transport ---

func (c *Client) doWithRetry(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doWithRetryPolicy(ctx, method, path, body, true)
}

func (c *Client) doQueryWithRetry(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doWithRetryPolicy(ctx, method, path, body, false)
}

func (c *Client) doWithRetryPolicy(
	ctx context.Context,
	method, path string,
	body any,
	retryRateLimits bool,
) (*http.Response, error) {
	var lastErr error
	for attempt := range maxRetries {
		resp, err := c.doRaw(ctx, method, path, body)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode < 400 {
			return resp, nil
		}

		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		closeBody(resp)

		apiErr := &APIError{
			StatusCode: resp.StatusCode,
			RetryAfter: resp.Header.Get("Retry-After"),
		}

		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(respBody, &errResp) == nil && errResp.Error != "" {
			apiErr.Message = errResp.Error
		} else {
			apiErr.Message = string(respBody)
		}

		// Retry 5xx responses and, for mutation/import calls, 429 responses.
		// Interactive queries surface 429 immediately so callers never appear
		// hung behind an invisible Retry-After sleep.
		retryable := isRetryableStatus(resp.StatusCode) && (resp.StatusCode != http.StatusTooManyRequests || retryRateLimits)
		if retryable && attempt < maxRetries-1 {
			delay := retryDelay(attempt, apiErr.RetryAfter)
			lastErr = apiErr
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
				continue
			}
		}

		return nil, apiErr
	}
	return nil, lastErr
}

// DoJSON sends a request and decodes a JSON response.
func (c *Client) DoJSON(ctx context.Context, method, path string, body any, target any) error {
	resp, err := c.doWithRetry(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer closeBody(resp)
	if target == nil {
		return nil
	}
	err = json.NewDecoder(limited(resp.Body)).Decode(target)
	if err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= http.StatusInternalServerError && status < 600)
}

func (c *Client) doRaw(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doRawWithAuth(ctx, method, path, body, true)
}

func (c *Client) doRawNoAuth(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doRawWithAuth(ctx, method, path, body, false)
}

func (c *Client) doRawWithAuth(
	ctx context.Context,
	method, path string,
	body any,
	withAuth bool,
) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withAuth && c.APIKey != "" {
		// checkRedirect keeps requests with this header, and so all of these, on their origin.
		req.Header.Set("X-API-Key", c.APIKey)
		if c.AccessClientID != "" && c.AccessClientSecret != "" {
			req.Header.Set("CF-Access-Client-Id", c.AccessClientID)
			req.Header.Set("CF-Access-Client-Secret", c.AccessClientSecret)
		}
	}
	req.Header.Set("User-Agent", c.UserAgent)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	return resp, nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) >= 10 {
		return errTooManyRedirects
	}
	first := via[0].URL
	hasCredential := via[0].Header.Get("X-API-Key") != ""
	if hasCredential && (req.URL.Scheme != first.Scheme || req.URL.Host != first.Host) {
		return errCrossOriginRedirect
	}
	return nil
}

func closeBody(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if d := parseRetryAfter(retryAfter, time.Now()); d > 0 {
		if d > maxRetryDelay {
			return maxRetryDelay
		}
		return d
	}
	delay := baseRetryDelay * time.Duration(math.Pow(2, float64(attempt)))
	if delay > maxRetryDelay {
		return maxRetryDelay
	}
	return delay
}

// parseRetryAfter parses a Retry-After header value, supporting both the
// delta-seconds form and the HTTP-date form. Returns 0 if the value is
// missing, unparseable, or non-positive. Mirrors the SDK contract in
// docs/client-sdk-contract.md.
func parseRetryAfter(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(header); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(header); err == nil {
		delta := when.Sub(now)
		if delta <= 0 {
			return 0
		}
		return delta
	}
	return 0
}

// limited reads an answer that is kept in memory. It fails when there is too much
// of it, so that a part never passes for the whole.
func limited(body io.Reader) io.Reader {
	return io.MultiReader(io.LimitReader(body, maxAnswer), &tooLarge{body})
}

type tooLarge struct{ rest io.Reader }

func (t *tooLarge) Read(p []byte) (int, error) {
	n, err := t.rest.Read(p[:min(len(p), 1)])
	if n > 0 {
		return 0, errAnswerTooLarge
	}
	return 0, err //nolint:wrapcheck // a reader returns io.EOF as it is
}
