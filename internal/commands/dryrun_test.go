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

	previews := 0
	for _, leaf := range leaves(rootCmd) {
		// Build candidate arg lists: positionals satisfying Args, then flag
		// variations so commands with mutually exclusive flags still get run.
		var pos []string
		for n := 0; n <= 3; n++ {
			p := make([]string, n)
			for i := range p {
				p[i] = "x"
			}
			if leaf.Args == nil || leaf.Args(leaf, p) == nil {
				pos = p
				break
			}
		}
		var flagSets [][]string
		var common []string
		leaf.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			switch {
			case f.Name == "from-file" || f.Name == "options-file":
				common = append(common, "--"+f.Name, body)
			case f.Name == "password-stdin" || f.Name == "off" || f.Name == "help":
			case f.Value.Type() == "bool":
				common = append(common, "--"+f.Name)
			case f.Value.Type() == "string":
				common = append(common, "--"+f.Name, "x")
			}
		})
		flagSets = append(flagSets, common, append([]string{"--off"}, without(common, "--on")...), nil)
		for _, fs := range flagSets {
			resetFlags(leaf)
			rootCmd.SetOut(io.Discard)
			rootCmd.SetErr(io.Discard)
			args := strings.Fields(leaf.CommandPath())[1:]
			args = append(args, pos...)
			args = append(args, fs...)
			args = append(args, "--dry-run")
			rootCmd.SetArgs(args)
			err := rootCmd.Execute()
			var dry *client.DryRunError
			if errors.As(err, &dry) {
				previews++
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
	if previews < 15 {
		t.Errorf("only %d commands reached the dry-run preview; the walk is not exercising the write paths", previews)
	}
}

func without(in []string, drop string) []string {
	var out []string
	for _, s := range in {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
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
