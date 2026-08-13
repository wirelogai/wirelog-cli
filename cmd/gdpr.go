package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wirelogai/wirelog-cli/internal/output"
)

// exportTimeout is as long as the server takes for an export at most.
const exportTimeout = 30 * time.Minute

var gdprYes bool

var gdprCmd = &cobra.Command{
	Use:   "gdpr",
	Short: "GDPR data export and deletion",
	Long:  "Export or delete user data for GDPR compliance.\n\nRequires a secret key (sk_) or access token with admin scope.",
}

var gdprExportCmd = &cobra.Command{
	Use:   "export <user-id>",
	Short: "Export all data for a user (NDJSON)",
	Long: `Stream everything stored about a user as NDJSON (one JSON object per line).
"record" says what a line is: "profile", "device", or "event".

It may take up to 30 minutes, unless you set --timeout.

Examples:
  wl gdpr export user123
  wl gdpr export user123 > user_data.jsonl`,
	Args: cobra.ExactArgs(1),
	RunE: runGDPRExport,
}

var gdprDeleteCmd = &cobra.Command{
	Use:   "delete <user-id>",
	Short: "Delete all data for a user (destructive)",
	Long: `Permanently delete a user's events, devices, and profile, and what those
devices sent before the user was known.

Examples:
  wl gdpr delete user123
  wl gdpr delete user123 --yes`,
	Args: cobra.ExactArgs(1),
	RunE: runGDPRDelete,
}

func init() {
	gdprDeleteCmd.Flags().BoolVar(&gdprYes, "yes", false, "Skip confirmation prompt")
	gdprCmd.AddCommand(gdprExportCmd)
	gdprCmd.AddCommand(gdprDeleteCmd)
	rootCmd.AddCommand(gdprCmd)
}

func runGDPRExport(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed("timeout") {
		flagTimeout = exportTimeout
	}
	c, err := newClient()
	if err != nil {
		return err
	}

	ctx, cancel := cmdContext()
	defer cancel()

	body, err := c.GDPRExport(ctx, args[0])
	if err != nil {
		handleAPIError(err, "gdpr")
		return err
	}
	defer func() { _ = body.Close() }()

	return output.CopyText(os.Stdout, body)
}

func runGDPRDelete(_ *cobra.Command, args []string) error {
	userID := args[0]

	if !gdprYes {
		fmt.Fprintf(os.Stderr, "Delete ALL data for user %q? This is permanent and cannot be undone.\nType the user ID to confirm: ", userID)
		reader := bufio.NewReader(os.Stdin)
		confirm, _ := reader.ReadString('\n')
		if strings.TrimSpace(confirm) != userID {
			return fmt.Errorf("confirmation did not match, aborting")
		}
	}

	c, err := newClient()
	if err != nil {
		return err
	}

	ctx, cancel := cmdContext()
	defer cancel()

	result, err := c.GDPRDelete(ctx, userID)
	if err != nil {
		handleAPIError(err, "gdpr")
		return err
	}

	format := resolveFormat()
	if format == output.FormatJSON {
		return output.PrintRawJSON(os.Stdout, map[string]any{
			"status": result.Status, "count": result.Count, "message": result.Message, "user_id": userID,
		})
	}
	switch {
	case result.Message != "":
		stderr("%s: %s", userID, result.Message)
	case result.Count == 0:
		stderr("Nothing is stored for user %s, so nothing was deleted", userID)
	default:
		stderr("Deleted all data for user %s (%d records)", userID, result.Count)
	}
	return nil
}
