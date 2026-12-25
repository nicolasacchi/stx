package commands

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestPowerUpsGet(t *testing.T) {
	const generic = `{"code":404,"error":"Not Found"}`
	const container = `{"body":{"identifier":"demo","powerUps":{"customLoader":true,"userAgentInfo":true,"fileProxy":false,"cookieKeeper":false}}}`
	for _, tt := range []struct {
		name, kind      string
		powerUp         int // status of the power-ups endpoint
		container       int // status of the container endpoint
		code            int // exit code
		active, options bool
		requests        int
	}{
		{"options served", "click-id-restorer", 200, 200, 0, true, true, 1},
		{"active", "custom-loader", 404, 200, 0, true, false, 2},
		{"active, underscores", "custom_loader", 404, 200, 0, true, false, 2},
		{"active, other field name", "user-agent-headers", 404, 200, 0, true, false, 2},
		{"off", "cookie-keeper", 404, 200, 0, false, false, 2},
		{"off, other field name", "proxy-files", 404, 200, 0, false, false, 2},
		{"no such field", "enricher", 404, 200, 4, false, false, 2},
		{"container not readable", "custom-loader", 404, 403, 4, false, false, 2},
		{"refused", "custom-loader", 403, 200, 2, false, false, 1},
		{"unknown type", "zzz", 404, 200, 3, false, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			serve(t, func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.Method+" "+r.URL.Path)
				if strings.Contains(r.URL.Path, "/power-ups/") {
					w.WriteHeader(tt.powerUp)
					if tt.powerUp == 200 {
						_, _ = io.WriteString(w, `{"body":{"isActive":true,"options":{"a":"b"}}}`)
					} else {
						_, _ = io.WriteString(w, generic)
					}
					return
				}
				w.WriteHeader(tt.container)
				_, _ = io.WriteString(w, container)
			})
			code := 0
			so, se := capture(t, func() {
				rootCmd.SetArgs([]string{"power-ups", "get", "demo", tt.kind})
				if err := rootCmd.Execute(); err != nil {
					code = ReportError(err, io.Discard, io.Discard)
				}
			})
			if code != tt.code || len(asked) != tt.requests {
				t.Fatalf("exit %d, asked %v, want exit %d and %d requests", code, asked, tt.code, tt.requests)
			}
			if code != 0 {
				if so != "" {
					t.Errorf("stdout = %s", so)
				}
				return
			}
			if got := gjson.Get(so, "body.isActive"); !got.IsBool() || got.Bool() != tt.active {
				t.Errorf("stdout = %s", so)
			}
			if gjson.Get(so, "body.options").Exists() != tt.options || strings.Contains(se, "no options for") == tt.options {
				t.Errorf("stdout = %s, stderr = %s", so, se)
			}
		})
	}
}

// Every type that can be switched can also be read.
func TestPowerUpFlagsCoverEveryType(t *testing.T) {
	var types []string
	for _, c := range powerUpsCmd.Commands() {
		if c.Name() == "get" || c.Name() == "help" {
			continue
		}
		types = append(types, c.Name())
		if powerUpFlags[c.Name()] == "" {
			t.Errorf("no container field for %s", c.Name())
		}
	}
	if len(types) != len(powerUpFlags) || slices.Contains(types, "") {
		t.Errorf("%d types, %d fields", len(types), len(powerUpFlags))
	}
}

// The options in the help are there to be copied, so they must be valid.
func TestPreviewHeaderHelpExample(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"power-ups", "preview-header-config"})
	if err != nil {
		t.Fatal(err)
	}
	_, example, _ := strings.Cut(cmd.Long, `{"header": "`)
	example, _, _ = strings.Cut(example, `"`)
	if len(example) < 60 || len(example) > 80 || !strings.Contains(cmd.Long, "60 to 80 characters") {
		t.Errorf("header %q in the help: want 60 to 80 characters, and the limit", example)
	}
}
