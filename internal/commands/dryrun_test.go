package commands

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/clicore/cierrors"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nicolasacchi/stx/internal/client"
)

type fakeTransport struct {
	mu   sync.Mutex
	reqs []string // "METHOD path"
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"name":"x","identifier":"x"}`)),
		Request:    r,
	}, nil
}

// readPosts are the POST endpoints documented as read-only.
var readPosts = []string{"/domains/validate", "/revalidate", "/custom-loader"}

func isReadRequest(req string) bool {
	if strings.HasPrefix(req, "GET ") {
		return true
	}
	for _, s := range readPosts {
		if strings.HasPrefix(req, "POST ") && strings.HasSuffix(req, s) {
			return true
		}
	}
	return false
}

func leaves(c *cobra.Command) []*cobra.Command {
	if !c.HasSubCommands() {
		return []*cobra.Command{c}
	}
	var out []*cobra.Command
	for _, s := range c.Commands() {
		out = append(out, leaves(s)...)
	}
	return out
}

func resetFlags(c *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	c.Flags().VisitAll(reset)
	c.InheritedFlags().VisitAll(reset)
	rootCmd.PersistentFlags().VisitAll(reset)
}

// TestDryRunNeverSendsWrites walks the whole command tree under --dry-run with
// a fake transport and fails if any state-changing request is sent.
func TestDryRunNeverSendsWrites(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("STAPE_API_KEY", "test-key")
	body := filepath.Join(dir, "body.json")
	if err := os.WriteFile(body, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ft := &fakeTransport{}
	client.Transport = ft
	t.Cleanup(func() { client.Transport = nil })

	// Per-flag fixtures so commands pass their own validation and reach the
	// client (a command that fails validation proves nothing).
	fixtures := map[string]string{"cdn-type": "stape", "connection-type": "stape"}
	previewed := map[string]bool{}
	gated := map[string]bool{}
	var cur string
	confirmObserver = func(string, string) { gated[cur] = true }
	t.Cleanup(func() { confirmObserver = nil })
	for _, leaf := range leaves(rootCmd) {
		// Always pass the positionals Args accepts (prefer more than zero).
		var pos []string
		for n := 3; n >= 0; n-- {
			p := make([]string, n)
			for i := range p {
				p[i] = "x"
			}
			if leaf.Args == nil || leaf.Args(leaf, p) == nil {
				pos = p
				break
			}
		}
		common := map[string][]string{}
		leaf.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			switch {
			case f.Name == "from-file" || f.Name == "options-file":
				common[f.Name] = []string{"--" + f.Name, body}
			case f.Name == "password-stdin" || f.Name == "off" || f.Name == "help":
			case f.Value.Type() == "bool":
				common[f.Name] = []string{"--" + f.Name}
			case f.Value.Type() == "string":
				v := "x"
				if fv, ok := fixtures[f.Name]; ok {
					v = fv
				}
				common[f.Name] = []string{"--" + f.Name, v}
			}
		})
		build := func(drop ...string) []string {
			var out []string
			for k, v := range common {
				skip := false
				for _, d := range drop {
					skip = skip || d == k
				}
				if !skip {
					out = append(out, v...)
				}
			}
			return out
		}
		flagSets := [][]string{
			build(),
			append(build("on"), "--off"),
			build("from-file"), // e.g. containers update --name (GET then PUT)
			build("name"),      // e.g. containers update --from-file
			nil,
		}
		for _, fs := range flagSets {
			resetFlags(leaf)
			rootCmd.SetOut(io.Discard)
			rootCmd.SetErr(io.Discard)
			args := strings.Fields(leaf.CommandPath())[1:]
			args = append(args, pos...)
			args = append(args, fs...)
			args = append(args, "--dry-run")
			rootCmd.SetArgs(args)
			cur = leaf.CommandPath()
			err := rootCmd.Execute()
			var dry *client.DryRunError
			if errors.As(err, &dry) {
				previewed[leaf.CommandPath()] = true
				var out, errb bytes.Buffer
				if code := ReportError(err, &out, &errb); code != 0 || !strings.Contains(out.String(), `"dry_run": true`) {
					t.Errorf("%v: dry-run preview code=%d out=%q", args, code, out.String())
				}
			}
			var ce *cierrors.APIError
			if errors.As(err, &ce) && ce.Kind == "write_locked" {
				t.Errorf("%v: --dry-run must not hit the write gate", args)
			}
		}
	}
	for _, r := range ft.reqs {
		if !isReadRequest(r) {
			t.Errorf("state-changing request sent under --dry-run: %s", r)
		}
	}
	// Every state-changing leaf must actually reach the client and be
	// previewed in at least one run.
	for _, leaf := range leaves(rootCmd) {
		doc := strings.ToLower(leaf.Short + " " + leaf.Long)
		marked := strings.Contains(doc, "requires --yes") || strings.Contains(doc, "destructive")
		// gated = its RunE actually called confirmDestructive in some run.
		if (marked || gated[leaf.CommandPath()]) && !previewed[leaf.CommandPath()] {
			t.Errorf("%s: write command never reached the dry-run preview; fix the test fixture", leaf.CommandPath())
		}
	}
}

func TestConfirmDestructive_WriteLockedExit6(t *testing.T) {
	yesFlag, dryRunFlag = false, false
	err := confirmDestructive("DELETE", "/api/v2/containers/x")
	var ce *cierrors.APIError
	if !errors.As(err, &ce) || ce.Kind != "write_locked" {
		t.Fatalf("want write_locked, got %v", err)
	}
	var out, errb bytes.Buffer
	if code := ReportError(err, &out, &errb); code != 6 {
		t.Fatalf("exit = %d, want 6", code)
	}
	if !strings.Contains(out.String(), `"kind": "write_locked"`) {
		t.Fatalf("envelope missing kind: %s", out.String())
	}
	yesFlag = true
	if err := confirmDestructive("DELETE", "/x"); err != nil {
		t.Fatalf("--yes: %v", err)
	}
	yesFlag = false
}

func TestConfirmFlagIsAliasOfYes(t *testing.T) {
	f := rootCmd.PersistentFlags().Lookup("confirm")
	if f == nil {
		t.Fatal("--confirm not registered")
	}
	resetFlags(rootCmd)
	if err := rootCmd.PersistentFlags().Set("confirm", "true"); err != nil {
		t.Fatal(err)
	}
	if !yesFlag {
		t.Fatal("--confirm did not set yesFlag")
	}
	resetFlags(rootCmd)
}

func TestConfigWritesHonourDryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "stx", "config.toml")
	cases := [][]string{
		{"config", "add", "demo", "--api-key", "secret-key-123456"},
		{"config", "use", "demo"},
		{"config", "remove", "demo"},
	}
	// Seed a real config first (no --dry-run) so use/remove have a target.
	resetFlags(configAddCmd)
	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs([]string{"config", "add", "demo", "--api-key", "seed-key-123456"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range cases {
		resetFlags(configAddCmd)
		rootCmd.SetArgs(append(args, "--dry-run"))
		err := rootCmd.Execute()
		var dry *client.DryRunError
		if !errors.As(err, &dry) {
			t.Fatalf("%v: want DryRunError, got %v", args, err)
		}
		var out, errb bytes.Buffer
		if code := ReportError(err, &out, &errb); code != 0 || !strings.Contains(out.String(), `"dry_run": true`) {
			t.Errorf("%v: code=%d out=%q", args, code, out.String())
		}
		if strings.Contains(out.String(), "secret-key") {
			t.Errorf("%v: preview leaks the API key", args)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Errorf("%v: config file changed under --dry-run", args)
		}
	}
	resetFlags(configAddCmd)
}

func TestUsersExportCSVHonoursDryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("STAPE_API_KEY", "test-key")
	ft := &fakeTransport{}
	client.Transport = ft
	t.Cleanup(func() { client.Transport = nil })
	target := filepath.Join(dir, "users.csv")

	resetFlags(usersExportCSVCmd)
	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs([]string{"users", "export-csv", "--out", target, "--dry-run"})
	err := rootCmd.Execute()
	t.Cleanup(func() { resetFlags(usersExportCSVCmd) })
	var dry *client.DryRunError
	if !errors.As(err, &dry) {
		t.Fatalf("want DryRunError, got %v", err)
	}
	if dry.Path != target {
		t.Errorf("preview path = %q, want %q", dry.Path, target)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Errorf("file written under --dry-run (stat err=%v)", statErr)
	}
	if len(ft.reqs) != 0 {
		t.Errorf("requests sent under --dry-run: %v", ft.reqs)
	}
	var out, errb bytes.Buffer
	if code := ReportError(err, &out, &errb); code != 0 || !strings.Contains(out.String(), target) {
		t.Errorf("code=%d out=%q", code, out.String())
	}
}
