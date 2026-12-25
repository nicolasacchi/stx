package commands

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// runWrite runs a command against a fake Stape: answers maps a path to its GET
// answer (404 when absent), a write is accepted. It returns the exit code,
// stdout and the writes sent as "METHOD path body".
func runWrite(t *testing.T, answers map[string]string, args ...string) (code int, stdout string, writes []string) {
	t.Helper()
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			writes = append(writes, r.Method+" "+r.URL.Path+" "+string(b))
			_, _ = io.WriteString(w, `{"body":{}}`)
			return
		}
		a, ok := answers[strings.TrimPrefix(r.URL.Path, "/api/v2/containers/demo")]
		switch {
		case !ok:
			w.WriteHeader(404)
		case a == "403":
			w.WriteHeader(403)
		default:
			_, _ = io.WriteString(w, a)
		}
	})
	cmd, _, err := rootCmd.Find(args)
	if err != nil {
		t.Fatal(err)
	}
	resetFlags(cmd)
	t.Cleanup(func() { resetFlags(cmd) })
	var out strings.Builder
	so, _ := capture(t, func() {
		rootCmd.SetArgs(args)
		if err := rootCmd.Execute(); err != nil {
			code = ReportError(err, &out, io.Discard)
		}
	})
	return code, so + out.String(), writes
}

func jsonFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPowerUpToggleBody(t *testing.T) {
	const cookies = `{"standard":{"ga":true},"custom":[],"bannerDismissed":true}`
	file := jsonFile(t, `{"a":1}`)
	null := jsonFile(t, `null`)
	for _, tt := range []struct {
		name    string
		args    []string
		answers map[string]string
		code    int
		body    string // "" when nothing must be sent
	}{
		{"tier A", []string{"ad-blocker", "--off"}, nil, 0, `{"isActive":false}`},
		{"file", []string{"bot-detection", "--on", "--options-file", file}, nil, 0, `{"isActive":true,"options":{"a":1}}`},
		{"file with --off", []string{"bot-detection", "--off", "--options-file", file}, nil, 0, `{"isActive":false,"options":{"a":1}}`},
		{"file with null", []string{"bot-detection", "--on", "--options-file", null}, nil, 1, ""},
		{"no file", []string{"bot-detection", "--on"}, nil, 1, ""},
		{"cookie-keeper needs the file", []string{"cookie-keeper", "--on"}, nil, 1, ""},
		{"block-request-by-ip without file", []string{"block-request-by-ip", "--on"}, nil, 0, `{"isActive":true}`},
		{"optional options stay out", []string{"enricher", "--off"}, nil, 0, `{"isActive":false}`},

		{"off, options served", []string{"bot-detection", "--off"}, map[string]string{"/power-ups/bot-detection": `{"body":{"isActive":true,"options":{"behaviour":"blockRequests"}}}`}, 0, `{"isActive":false,"options":{"behaviour":"blockRequests"}}`},
		{"off, options not served", []string{"dedicated-ip", "--off"}, map[string]string{"": `{"body":{}}`}, 3, ""},
		{"off, options null", []string{"dedicated-ip", "--off"}, map[string]string{"/power-ups/dedicated-ip": `{"body":{"isActive":true,"options":null}}`}, 3, ""},
		{"off, read refused", []string{"dedicated-ip", "--off"}, map[string]string{"/power-ups/dedicated-ip": "403"}, 2, ""},
		{"off, from the container", []string{"cookie-keeper", "--off"}, map[string]string{"": `{"body":{"cookieKeeperOptions":` + cookies + `}}`}, 0, `{"isActive":false,"options":` + cookies + `}`},
		{"off, container has none", []string{"cookie-keeper", "--off"}, map[string]string{"": `{"body":{"cookieKeeperOptions":null}}`}, 3, ""},
		{"off, container refused", []string{"anonymizer", "--off"}, map[string]string{"": "403"}, 2, ""},
		{"off, anonymizer", []string{"anonymizer", "--off"}, map[string]string{"": `{"body":{"anonymizeOptions":{"uid":"r"}}}`}, 0, `{"isActive":false,"options":{"uid":"r"}}`},

		{"off, proxy files", []string{"proxy-files", "--off"}, map[string]string{"/proxy-files": `{"body":[{"identifier":"i","originalFileUrl":"https://example.com/a.js","customPath":"/a","cacheMaxAge":31536000,"createdAt":"x"}]}`}, 0,
			`{"isActive":false,"options":[{"cacheMaxAge":31536000,"customPath":"/a","originalFileUrl":"https://example.com/a.js"}]}`},
		{"off, no proxy files", []string{"proxy-files", "--off"}, map[string]string{"/proxy-files": `[]`}, 0, `{"isActive":false,"options":[]}`},
		{"off, proxy file without age", []string{"proxy-files", "--off"}, map[string]string{"/proxy-files": `[{"originalFileUrl":"https://example.com/a.js","customPath":"/a"}]`}, 3, ""},
		{"off, proxy files not a list", []string{"proxy-files", "--off"}, map[string]string{"/proxy-files": `{"body":{}}`}, 3, ""},
		{"off, schedule", []string{"schedule", "--off"}, map[string]string{"/schedules": `[{"identifier":"i","path":"/p","frequencyType":"onceADay","hour":0,"minute":5,"domain":{"identifier":"d","sslKey":"secret"}},{"identifier":"j","path":"/q","frequencyType":"everyHour","hour":null,"domain":null}]`}, 0,
			`{"isActive":false,"options":[{"domain":{"identifier":"d"},"frequencyType":"onceADay","hour":0,"minute":5,"path":"/p"},{"frequencyType":"everyHour","path":"/q"}]}`},

		{"user-id off", []string{"user-id", "--off"}, nil, 0, `{"isActive":false,"options":{}}`},
		{"user-id on keeps the state", []string{"user-id", "--on"}, map[string]string{"": `{"body":{"stapeCrossDomainIdHeaderEnabled":true}}`}, 0, `{"isActive":true,"options":{"crossDomainId":true}}`},
		{"user-id on, state unknown", []string{"user-id", "--on"}, map[string]string{"": `{"body":{}}`}, 3, ""},
		{"user-id with file", []string{"user-id", "--on", "--options-file", jsonFile(t, `{"crossDomainId":false}`)}, nil, 0, `{"isActive":true,"options":{"crossDomainId":false}}`},

		{"custom-loader", []string{"custom-loader", "--on"}, nil, 0, `{"isActive":true}`},
		{"custom-loader bypass on", []string{"custom-loader", "--on", "--use-adblock-bypass"}, nil, 0, `{"isActive":true,"useAdblockBypass":true}`},
		{"custom-loader bypass off", []string{"custom-loader", "--on", "--use-adblock-bypass=false"}, nil, 0, `{"isActive":true,"useAdblockBypass":false}`},
		{"custom-loader off with bypass", []string{"custom-loader", "--off", "--use-adblock-bypass"}, nil, 1, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := slices.Concat([]string{"power-ups", tt.args[0], "demo", "--yes"}, tt.args[1:])
			code, out, writes := runWrite(t, tt.answers, args...)
			var want []string
			if tt.body != "" {
				want = []string{"PATCH /api/v2/containers/demo/power-ups/" + tt.args[0] + " " + tt.body}
			}
			if code != tt.code || !slices.Equal(writes, want) {
				t.Errorf("exit %d, sent %q, want exit %d and %q (%s)", code, writes, tt.code, want, out)
			}
			if code == 3 && !strings.Contains(gjson.Get(out, "hint").String(), "--options-file") {
				t.Errorf("no way out in %s", out)
			}
		})
	}
}

const containerAnswer = `{"body":{"identifier":"demo","name":"old","code":"abc","anonymizeOptions":{"uid":"r"},
"codeSettings":{"domain":"example.com","webGtmId":"GTM-X","platform":"other","userIdentifierType":null,"userIdentifierValue":null,"htmlAttribute":null,"useCookieKeeper":true,"customProxyPath":null,"dataLayer":"dataLayer","useCdn":true,"useAdblockBypass":true,"useOriginalGtmCode":false},
"geoHeaders":true,"xmlToJsonEnabled":false,"delayEnabled":null,"stapeUserIdHeaderEnabled":true,"botIndexEnabled":false,"userAgentHeaders":true,"serviceAccountEnabled":false}}`

func TestContainersUpdateName(t *testing.T) {
	const settings = `"codeSettings":{"customProxyPath":null,"domain":"example.com","htmlAttribute":null,"platform":"other","useCookieKeeper":true,"userIdentifierType":null,"userIdentifierValue":null,"webGtmId":"GTM-X"}`
	const rest = `"botIndexEnabled":false,"code":"abc",` + settings + `,"geoHeaders":true,"name":"new","stapeUserIdHeaderEnabled":true,"userAgentHeaders":true,"xmlToJsonEnabled":false}`
	for _, tt := range []struct {
		name, region string
		old, new     string // replacement in the answer
		code         int
		body, why    string
	}{
		{"eu", "eu", "", "", 0, `{"anonymizeOptions":{"uid":"r"},` + rest, ""},
		{"global", "global", "", "", 0, `{` + rest, ""},
		{"eu, no anonymize options", "eu", `{"uid":"r"}`, `null`, 0, `{` + rest, ""},
		{"service account", "eu", `"serviceAccountEnabled":false`, `"serviceAccountEnabled":true`, 3, "", "serviceAccountCredentials"},
		{"service account unknown", "eu", `"serviceAccountEnabled":false`, `"x":0`, 3, "", "serviceAccountCredentials"},
		{"field missing", "eu", `"geoHeaders":true,`, ``, 3, "", "geoHeaders"},
		{"proxy path missing", "eu", `"customProxyPath":null,`, ``, 3, "", "codeSettings.customProxyPath"},
		{"cookie-keeper setting missing", "eu", `"useCookieKeeper":true,`, ``, 3, "", "codeSettings.useCookieKeeper"},
		{"eu, anonymize options missing", "eu", `"anonymizeOptions":{"uid":"r"},`, ``, 3, "", "anonymizeOptions"},
		{"eu, anonymizer on without options", "eu", `"anonymizeOptions":{"uid":"r"}`, `"anonymizerEnabled":true,"anonymizeOptions":null`, 3, "", "anonymizeOptions"},
		{"global, anonymize options missing", "global", `"anonymizeOptions":{"uid":"r"},`, ``, 0, `{` + rest, ""},
		{"no code settings", "eu", `"codeSettings":{`, `"codeSettings":null,"x":{`, 3, "", "codeSettings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			answers := map[string]string{"": strings.Replace(containerAnswer, tt.old, tt.new, 1)}
			code, out, writes := runWrite(t, answers, "containers", "update", "demo", "--name", "new", "--region", tt.region, "--yes")
			var want []string
			if tt.body != "" {
				want = []string{"PUT /api/v2/containers/demo " + tt.body}
			}
			if code != tt.code || !slices.Equal(writes, want) {
				t.Errorf("exit %d, sent %q, want exit %d and %q", code, writes, tt.code, want)
			}
			if tt.why != "" && (!strings.Contains(gjson.Get(out, "error").String(), tt.why) || !strings.Contains(gjson.Get(out, "hint").String(), "--from-file")) {
				t.Errorf("error = %s", out)
			}
		})
	}
}

func TestCustomLoaderGenerate(t *testing.T) {
	var body string
	status := 200
	args := []string{"custom-loader", "generate", "demo", "--web-gtm-id", "GTM-X", "--domain", "example.com"}
	run := func() (code int, out string) {
		serve(t, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"body":{}}`)
		})
		resetFlags(customLoaderGenerateCmd)
		t.Cleanup(func() { resetFlags(customLoaderGenerateCmd) })
		var sb strings.Builder
		_, _ = capture(t, func() {
			rootCmd.SetArgs(args)
			if err := rootCmd.Execute(); err != nil {
				code = ReportError(err, &sb, io.Discard)
			}
		})
		return code, sb.String()
	}
	if code, out := run(); code != 0 || body != `{"dataLayerObjectName":"dataLayer","domain":"example.com","sameOriginPath":null,"source":null,"userIdentifierType":null,"userIdentifierValue":null,"webGtmId":"GTM-X"}` {
		t.Errorf("exit %d, body %s, %s", code, body, out)
	}
	args = append(args, "--source", "other", "--data-layer-object", "dl", "--user-identifier-type", "cookie", "--user-identifier-value", "uid", "--same-origin-path", "/p")
	if code, out := run(); code != 0 || body != `{"dataLayerObjectName":"dl","domain":"example.com","sameOriginPath":"/p","source":"other","userIdentifierType":"cookie","userIdentifierValue":"uid","webGtmId":"GTM-X"}` {
		t.Errorf("exit %d, body %s, %s", code, body, out)
	}
	status = 400
	args = append(args[:3:3], "--from-file", jsonFile(t, `{"a":1}`))
	if code, out := run(); code != 3 || body != `{"a":1}` {
		t.Errorf("exit %d, body %s, %s", code, body, out)
	}
}
