package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nicolasacchi/clicore/cierrors"
	"github.com/nicolasacchi/clicore/cobrahelp"
	cliredact "github.com/nicolasacchi/clicore/redact"
	"github.com/nicolasacchi/stx/internal/client"
	"github.com/nicolasacchi/stx/internal/config"
	"github.com/nicolasacchi/stx/internal/output"
	"github.com/spf13/cobra"
)

// Persistent flag values. cobra binds these in init().
var (
	apiKeyFlag    string
	regionFlag    string
	workspaceFlag string
	projectFlag   string
	jsonFlag      bool
	jqFlag        string
	verboseFlag   bool
	limitFlag     int
	timeoutFlag   string
	yesFlag       bool
	dryRunFlag    bool
)

var rootCmd = &cobra.Command{
	Use:           "stx",
	Short:         "stx — Stape Explorer CLI",
	Long:          "Read-and-write CLI for the Stape API. JSON output, gjson --jq filters, multi-region, multi-project, multi-workspace.",
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		output.Limit = limitFlag
		output.NoLimit = limitFlag == 0 && cmd.Flags().Changed("limit")
		return refuseBlank(cmd, args)
	},
}

// SetVersion is called by main.go before Execute.
func SetVersion(v string) {
	rootCmd.Version = v
}

// Execute runs the root command.
func Execute() error {
	return cobrahelp.Execute(rootCmd)
}

func init() {
	rootCmd.PersistentFlags().StringVar(&apiKeyFlag, "api-key", "", "Stape API key (overrides STAPE_API_KEY env / config)")
	rootCmd.PersistentFlags().StringVar(&regionFlag, "region", "", "Stape region: eu (default) or global")
	rootCmd.PersistentFlags().StringVar(&workspaceFlag, "workspace", "", "Stape workspace UUID (X-WORKSPACE header)")
	rootCmd.PersistentFlags().StringVar(&projectFlag, "project", "", "Named project block from ~/.config/stx/config.toml")
	rootCmd.PersistentFlags().BoolVar(&jsonFlag, "json", false, "Force JSON output even on TTY")
	rootCmd.PersistentFlags().StringVar(&jqFlag, "jq", "", "gjson filter expression (NOT real jq)")
	rootCmd.PersistentFlags().BoolVarP(&verboseFlag, "verbose", "v", false, "Log HTTP requests to stderr")
	rootCmd.PersistentFlags().IntVar(&limitFlag, "limit", 0, "Cap the rows printed (unset: 100 when CLAUDECODE is set, else no cap; 0: no cap)")
	rootCmd.PersistentFlags().StringVar(&timeoutFlag, "timeout", "30s", "HTTP timeout (e.g. 60s, 2m)")
	rootCmd.PersistentFlags().BoolVar(&yesFlag, "yes", false, "Confirm destructive commands (alias: --confirm)")
	rootCmd.PersistentFlags().BoolVar(&yesFlag, "confirm", false, "Alias for --yes")
	rootCmd.PersistentFlags().BoolVar(&dryRunFlag, "dry-run", false, "Print the intended mutation and exit 0 without sending any state-changing request")

	rootCmd.AddCommand(
		containersCmd, configCmd, analyticsCmd, monitoringCmd, domainsCmd, powerUpsCmd,
		customLoaderCmd, proxyFilesCmd, schedulesCmd,
		usersCmd, apiKeysCmd, partnerCheckerCmd, resourcesCmd,
	)
}

// confirmObserver is a test hook called on every confirmDestructive.
var confirmObserver func(method, path string)

// confirmDestructive gates a state-changing command. It returns nil when --yes
// (or --confirm) was set, or under --dry-run (the client then refuses to send
// the write and the preview is printed instead). Otherwise it returns a
// write_locked error: exit 6 with the fleet JSON error envelope.
func confirmDestructive(method, path string) error {
	if confirmObserver != nil {
		confirmObserver(method, path)
	}
	if yesFlag || dryRunFlag {
		return nil
	}
	return &cierrors.APIError{
		Kind:   "write_locked",
		Detail: fmt.Sprintf("%s %s requires confirmation", method, path),
		Hint:   "re-run with --yes (or --confirm) to proceed, or --dry-run to preview",
	}
}

// ReportError renders err for the process boundary and returns the exit code.
// A --dry-run preview is success (exit 0, preview JSON on stdout); every other
// error is the fleet JSON envelope on stdout plus a plain line on stderr.
func ReportError(err error, stdout, stderr io.Writer) int {
	var dry *client.DryRunError
	if errors.As(err, &dry) {
		preview := map[string]any{"dry_run": true, "method": dry.Method, "path": dry.Path}
		if len(dry.Body) > 0 {
			preview["body"] = maskSecrets(dry.Path, dry.Body)
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(preview)
		return 0
	}
	env := map[string]any{"error": err.Error()}
	code := 1
	var ce *cierrors.APIError
	var ae *client.APIError
	switch {
	case errors.As(err, &ce):
		env["error"] = ce.Detail
		env["kind"] = ce.Kind
		if ce.Hint != "" {
			env["hint"] = ce.Hint
		}
		if ce.Status != 0 {
			env["status"] = ce.Status
		}
		code = ce.ExitCode()
	case errors.As(err, &ae):
		env["status"] = ae.StatusCode
		env["kind"] = cierrors.KindForStatus(ae.StatusCode)
		code = ae.ExitCode()
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(env)
	_, _ = fmt.Fprintln(stderr, "error:", err)
	return code
}

// maskSecrets masks the secrets in the body of a --dry-run preview: passwords and
// service-account credentials. The other fields stay as they are.
func maskSecrets(path string, body json.RawMessage) json.RawMessage {
	var fields map[string]any
	if json.Unmarshal(body, &fields) != nil {
		return body
	}
	secrets := []string{"password", "serviceAccountCredentials"}
	if strings.HasSuffix(path, "/power-ups/service-account") {
		secrets = append(secrets, "options")
	}
	found := false
	for _, k := range secrets {
		if fields[k] != nil {
			fields[k] = cliredact.Marker
			found = true
		}
	}
	if !found {
		return body
	}
	masked, _ := json.Marshal(fields)
	return masked
}

// readBodyFile reads a JSON file from disk and returns the raw bytes.
// Validates by attempting to parse as JSON; rejects empty files.
func readBodyFile(path string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("--from-file path required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s: empty file", path)
	}
	var probe any
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON: %w", path, err)
	}
	return data, nil
}

// getClient resolves credentials and constructs the HTTP client.
func getClient() (*client.Client, *config.Credentials, error) {
	creds, err := config.LoadCredentials(apiKeyFlag, regionFlag, workspaceFlag, projectFlag)
	if err != nil {
		return nil, nil, err
	}
	if verboseFlag {
		client.SetVerboseDest(os.Stderr)
	}
	timeout, err := time.ParseDuration(timeoutFlag)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid --timeout %q: %w", timeoutFlag, err)
	}
	c := client.New(creds.APIKey, creds.Region, creds.Workspace, verboseFlag, timeout)
	c.SetDryRun(dryRunFlag)
	return c, creds, nil
}

// ctx returns a request context. Reserved for future timeout flag.
func ctx() context.Context { return context.Background() }

// resolveContainer returns the explicit positional arg or the per-project default_container.
func resolveContainer(args []string, creds *config.Credentials) (string, error) {
	if len(args) > 0 && args[0] != "" {
		return args[0], nil
	}
	if creds != nil && creds.DefaultContainer != "" {
		return creds.DefaultContainer, nil
	}
	return "", fmt.Errorf("container ID required (positional arg or default_container in config)")
}
