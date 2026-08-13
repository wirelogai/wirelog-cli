// Package cmd implements the WireLog CLI command tree.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/wirelogai/wirelog-cli/internal/client"
	"github.com/wirelogai/wirelog-cli/internal/config"
	"github.com/wirelogai/wirelog-cli/internal/output"
)

// Build info, injected via ldflags.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Global flags.
var (
	flagAPIKey  string
	flagHost    string
	flagFormat  string
	flagJSON    bool
	flagNoColor bool
	flagTimeout time.Duration
	flagQuiet   bool
)

var rootCmd = &cobra.Command{
	Use:           "wl",
	Short:         "WireLog CLI — analytics for agents and LLMs",
	Long:          "Headless analytics from your terminal. Events in, insights out.\n\nhttps://wirelog.ai",
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	pf := rootCmd.PersistentFlags()
	pf.StringVar(&flagAPIKey, "api-key", "", "API key (overrides WIRELOG_API_KEY)")
	pf.StringVar(&flagHost, "host", "", "WireLog server URL (overrides WIRELOG_HOST)")
	pf.StringVar(&flagFormat, "format", "auto", "Output format: table, json, csv, markdown")
	pf.BoolVar(&flagJSON, "json", false, "Shorthand for --format=json")
	pf.BoolVar(&flagNoColor, "no-color", false, "Disable color output")
	pf.DurationVar(&flagTimeout, "timeout", 30*time.Second, "Request timeout")
	pf.BoolVar(&flagQuiet, "quiet", false, "Suppress non-essential stderr output")
}

// Execute runs the root command.
func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		fmt.Fprintln(os.Stderr, output.EscapeText(err.Error()))
		os.Exit(1)
	}
}

// resolveFormat returns the resolved output format from flags.
func resolveFormat() output.Format {
	if flagJSON {
		return output.FormatJSON
	}
	return output.ResolveFormat(output.Format(flagFormat))
}

var errNoHost = errors.New("no WireLog server configured. Run 'wl config init', set WIRELOG_HOST, or pass --host")

// newClient creates a configured API client from resolved config.
func newClient() (*client.Client, error) {
	cfg := config.Resolve(flagAPIKey, flagHost)
	if cfg.APIKey == "" {
		if cfg.BlockedProjectHostKey {
			return nil, fmt.Errorf("refusing to send an inherited API key to the host in .wirelog.json; configure its api_key or explicitly override both host and key")
		}
		return nil, fmt.Errorf("no API key configured. Run 'wl config init' or set WIRELOG_API_KEY")
	}
	if cfg.Host == "" {
		return nil, errNoHost
	}
	c := client.New(cfg.Host, cfg.APIKey, version, flagTimeout)
	c.AccessClientID, c.AccessClientSecret = cfg.AccessClientID, cfg.AccessClientSecret
	return c, nil
}

// newClientNoAuth creates a client that doesn't require an API key.
func newClientNoAuth() (*client.Client, error) {
	cfg := config.Resolve(flagAPIKey, flagHost)
	if cfg.Host == "" {
		return nil, errNoHost
	}
	return client.New(cfg.Host, "", version, flagTimeout), nil
}

// cmdContext returns a context with the configured timeout.
func cmdContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), flagTimeout)
}

// stderr prints a diagnostic message to stderr (unless --quiet).
func stderr(format string, args ...any) {
	if !flagQuiet {
		fmt.Fprintln(os.Stderr, output.EscapeText(fmt.Sprintf(format, args...)))
	}
}

// handleAPIError prints a user-friendly error message for API errors.
func handleAPIError(err error, operation string) {
	apiErr, ok := err.(*client.APIError)
	if !ok {
		fmt.Fprintf(os.Stderr, "Error: %s\n", output.EscapeText(err.Error()))
		return
	}

	fmt.Fprintf(os.Stderr, "Error: %s\n", output.EscapeText(apiErr.Message))

	if apiErr.IsAuthError() {
		fmt.Fprintln(os.Stderr, client.AuthHint(operation))
	}
	if apiErr.IsRateLimit() && apiErr.RetryAfter != "" {
		fmt.Fprintf(os.Stderr, "Rate limited. Retry after %s seconds.\n", output.EscapeTerminal(apiErr.RetryAfter))
	}
}
