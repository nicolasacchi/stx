package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tidwall/gjson"
)

// A blank value must not fall back to the default container or drop a filter:
// it fails before any request.
func TestBlankValuesAreRefused(t *testing.T) {
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"argument 1", []string{"power-ups", "ad-blocker", "", "--on", "--yes"}},
		{"argument 1", []string{"power-ups", "ad-blocker", " ", "--on", "--dry-run"}},
		{"argument 1", []string{"analytics", "enable", "", "--yes"}},
		{"argument 1", []string{"containers", "get", ""}},
		{"argument 2", []string{"domains", "get", "demo", ""}},
		{"--platform", []string{"monitoring", "logs", "aggregated", "demo", "--platform", ""}},
		{"--since", []string{"monitoring", "logs", "aggregated", "demo", "--since", ""}},
		{"--workspace", []string{"analytics", "enable", "demo", "--yes", "--workspace", ""}},
		{"--project", []string{"analytics", "enable", "demo", "--yes", "--project", ""}},
	} {
		var code int
		var out string
		var writes []string
		config := filepath.Join(t.TempDir(), "stx", "config.toml")
		if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, []byte("default_project = \"p\"\n[projects.p]\napi_key = \"k\"\ndefault_container = \"other\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_CONFIG_HOME", filepath.Dir(filepath.Dir(config)))
		code, out, writes = runWrite(t, nil, tt.args...)
		if code != 3 || !strings.Contains(out, tt.want+" is blank") || !strings.Contains(out, "shell variable") || len(writes) != 0 {
			t.Errorf("%q: code = %d, writes = %q, out = %s", tt.args, code, writes, out)
		}
	}
}

func TestBlankValuesThatStayValid(t *testing.T) {
	if err := refuseBlank(&cobra.Command{Use: cobra.ShellCompRequestCmd}, []string{""}); err != nil {
		t.Errorf("shell completion: err = %v", err)
	}
	args := []string{"power-ups", "ad-blocker", "demo", "--on", "--yes", "--jq", "", "--api-key", ""}
	if code, out, _ := runWrite(t, nil, args...); code != 0 {
		t.Errorf("%q: code = %d, out = %s", args, code, out)
	}
}

func TestDryRunMasksSecrets(t *testing.T) {
	const secret = "hunter2"
	key := jsonFile(t, `{"private_key":"`+secret+`"}`)
	form := jsonFile(t, `{"name":"shop","serviceAccountCredentials":"`+secret+`"}`)
	for _, tt := range []struct {
		args         []string
		masked, kept string
	}{
		{[]string{"users", "create", "--username", "jane", "--password", secret}, "password", `body.username="jane"`},
		{[]string{"power-ups", "service-account", "demo", "--on", "--options-file", key}, "options", `body.isActive=true`},
		{[]string{"containers", "update", "demo", "--from-file", form}, "serviceAccountCredentials", `body.name="shop"`},
		{[]string{"power-ups", "bot-detection", "demo", "--on", "--options-file", jsonFile(t, `{"behaviour":"addHeaders"}`)}, "", `body.options.behaviour="addHeaders"`},
	} {
		code, out, writes := runWrite(t, nil, append(tt.args, "--dry-run")...)
		path, want, _ := strings.Cut(tt.kept, "=")
		if code != 0 || len(writes) != 0 || strings.Contains(out, secret) || gjson.Get(out, path).Raw != want {
			t.Errorf("%q: code = %d, out = %s", tt.args, code, out)
		}
		if tt.masked != "" && gjson.Get(out, "body."+tt.masked).String() == "" {
			t.Errorf("%q: %s is not in the preview: %s", tt.args, tt.masked, out)
		}
	}
}
