package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidwall/gjson"

	"github.com/nicolasacchi/stx/internal/client"
)

// toServer sends every request to a local server instead of the Stape hosts.
type toServer struct{ host string }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", s.host
	return http.DefaultTransport.RoundTrip(r)
}

// serve starts a local server and points the commands at it.
func serve(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STAPE_API_KEY", "test-key")
	srv := httptest.NewServer(h)
	u, _ := url.Parse(srv.URL)
	client.Transport = toServer{u.Host}
	t.Cleanup(func() {
		client.Transport = nil
		srv.Close()
	})
}

// capture runs fn and returns what it wrote to stdout and stderr.
func capture(t *testing.T, fn func()) (string, string) {
	t.Helper()
	files := [2]*os.File{}
	for i := range files {
		f, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		files[i] = f
	}
	oo, oe := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = files[0], files[1]
	defer func() { os.Stdout, os.Stderr = oo, oe }()
	fn()
	var out [2]string
	for i, f := range files {
		b, _ := os.ReadFile(f.Name())
		out[i] = string(b)
		_ = f.Close()
	}
	return out[0], out[1]
}

func run(t *testing.T, args ...string) (string, string) {
	t.Helper()
	var err error
	so, se := capture(t, func() {
		rootCmd.SetArgs(args)
		err = rootCmd.Execute()
	})
	for _, l := range leaves(rootCmd) {
		resetFlags(l)
	}
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return so, se
}

func TestLogsDetailed(t *testing.T) {
	const newest = 1767225600 // 2026-01-01T00:00:00Z
	var partial bool
	serve(t, func(w http.ResponseWriter, _ *http.Request) {
		var rows []string
		for i := range 1000 {
			rows = append(rows, fmt.Sprintf(`{"Id":"e%d","Date":%d}`, i, newest-i/10))
		}
		fmt.Fprintf(w, `{"body":{"items":[%s],"partial":%v},"error":{}}`, strings.Join(rows, ","), partial)
	})
	cmd := func(extra ...string) []string {
		return append([]string{"monitoring", "logs", "detailed", "demo", "--from", "2025-12-31T22:00:00Z"}, extra...)
	}
	const note = "1000 events from 2025-12-31T23:58:21Z to 2026-01-01T00:00:00Z; for older ones use --from 2025-12-31T22:00:00Z --to 2025-12-31T23:58:22Z"

	for _, tt := range []struct {
		agent   string
		args    []string
		partial bool
		rows    int64
		capped  bool
	}{
		{"", cmd(), true, 1000, false},
		{"", cmd(), false, 1000, false},
		{"", cmd("--limit", "3"), true, 3, true},
		{"1", cmd("--limit", "3"), true, 3, true},
		{"1", cmd(), false, 100, true},
		{"1", cmd("--limit", "0"), false, 1000, false},
		{"", cmd("--limit", "0"), false, 1000, false},
		{"1", cmd("--limit", "5000"), false, 1000, false},
		{"1", cmd(), false, 100, true}, // an earlier --limit 0 does not stay
	} {
		t.Setenv("CLAUDECODE", tt.agent)
		partial = tt.partial
		so, se := run(t, tt.args...)
		if n := gjson.Get(so, "body.items.#").Int(); n != tt.rows || gjson.Get(so, "body.partial").Bool() != tt.partial {
			t.Errorf("%+v: %d rows", tt, n)
		}
		if strings.Contains(se, note) != tt.partial || strings.Contains(se, "output capped to") != tt.capped {
			t.Errorf("%+v: stderr = %q", tt, se)
		}
	}
}

// A caller that follows the note must reach the start of the window, also when
// one second alone fills an answer.
func TestLogsDetailedNoteMovesOn(t *testing.T) {
	const busy, start = 1767225600, 1767225598 // 2026-01-01T00:00:00Z and two seconds before
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		from, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
		to, _ := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
		sec := min(to-1, busy)
		row := fmt.Sprintf(`{"Id":"e","Date":%d}`, sec)
		rows := strings.TrimSuffix(strings.Repeat(row+",", 1000), ",")
		fmt.Fprintf(w, `{"body":{"items":[%s],"partial":%v},"error":{}}`, rows, sec >= from)
	})
	to := "2026-01-01T00:01:00Z"
	var ends []string
	for range 10 {
		_, se := run(t, "monitoring", "logs", "detailed", "demo", "--from", utcTime(start), "--to", to)
		_, next, ok := strings.Cut(se, " --to ")
		if !ok {
			if !strings.Contains(se, "narrow it with --platform or --event-type") {
				t.Errorf("last note = %q", se)
			}
			break
		}
		to, _, _ = strings.Cut(next, " ")
		ends = append(ends, to)
	}
	want := "2026-01-01T00:00:01Z 2026-01-01T00:00:00Z 2025-12-31T23:59:59Z"
	if got := strings.Join(ends, " "); got != want {
		t.Errorf("suggested ends = %s, want %s", got, want)
	}
}

func TestLogsAggregatedNote(t *testing.T) {
	now := time.Date(2026, 1, 10, 15, 0, 0, 0, time.UTC)
	at := func(d, h int) int64 { return time.Date(2026, 1, d, h, 0, 0, 0, time.UTC).Unix() }
	for _, tt := range []struct {
		q    client.LogsQuery
		want string
	}{
		{client.LogsQuery{Start: at(10, 14), End: at(10, 15)}, "nothing to count: use --since 24h"},
		{client.LogsQuery{Start: at(9, 15), End: at(10, 15)}, "covers 2026-01-09 to 2026-01-09"},
		{client.LogsQuery{Start: at(5, 10), End: at(5, 11)}, "covers 2026-01-05 to 2026-01-05"},
		{client.LogsQuery{Start: at(5, 10), End: at(6, 0)}, "covers 2026-01-05 to 2026-01-06"},
		{client.LogsQuery{Start: at(5, 10)}, "covers 2026-01-05 to 2026-01-09"},
		{client.LogsQuery{}, "leaves out the current one"},
	} {
		if got := aggregatedNote(tt.q, now); !strings.Contains(got, tt.want) {
			t.Errorf("%+v: %q, want %q", tt.q, got, tt.want)
		}
	}

	serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"body":[],"error":{}}`) })
	so, se := run(t, "monitoring", "logs", "aggregated", "demo", "--since", "1s")
	if !strings.HasPrefix(se, "note: the API counts whole UTC days") || !json.Valid([]byte(so)) {
		t.Errorf("stdout=%q stderr=%q", so, se)
	}
}

const aggregated = `{"body":[{"platform":"A","eventTypes":[{"eventType":"View","totalCount":1200},{"eventType":"Buy","totalCount":30}]},{"platform":"B","eventTypes":[{"eventType":"View","totalCount":4}]}],"error":{}}`

func TestOverviewLastDay(t *testing.T) {
	var mu sync.Mutex
	var query url.Values
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/aggregated") {
			mu.Lock()
			query = r.URL.Query()
			mu.Unlock()
			_, _ = io.WriteString(w, aggregated)
			return
		}
		_, _ = io.WriteString(w, `{"body":{}}`)
	})
	before := lastCompleteDay(time.Now())
	so, _ := run(t, "overview", "demo", "--json")
	if lastCompleteDay(time.Now()) != before {
		t.Skip("the UTC day changed during the test")
	}
	if query.Get("start") != strconv.FormatInt(before.Unix(), 10) || query.Get("end") != strconv.FormatInt(before.Unix()+86399, 10) {
		t.Errorf("window = %v, want the whole of %s", query, before)
	}
	if gjson.Get(so, "logs_date").String() != before.Format(time.DateOnly) || gjson.Get(so, "logs_last_day.body.#").Int() != 2 || gjson.Get(so, "logs_1h").Exists() {
		t.Errorf("json = %s", so)
	}
}

func TestLastCompleteDay(t *testing.T) {
	// 00:30 at UTC+1 is still the day before in UTC.
	now := time.Date(2026, 3, 1, 0, 30, 0, 0, time.FixedZone("CET", 3600))
	if got := lastCompleteDay(now).Format(time.RFC3339); got != "2026-02-27T00:00:00Z" {
		t.Errorf("got %s", got)
	}
}

func TestDashboardSumsEventTypes(t *testing.T) {
	ok := fetchResult{data: []byte(`{"body":{}}`)}
	day := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	so, _ := capture(t, func() {
		renderDashboard("demo", day, ok, ok, ok, ok, fetchResult{data: []byte(aggregated)})
	})
	if !strings.Contains(so, "Traffic on 2026-01-09") || !strings.Contains(so, "1,234 events") {
		t.Errorf("dashboard = %s", so)
	}
}
