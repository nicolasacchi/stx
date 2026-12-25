// Package output handles JSON / table rendering and gjson filtering.
//
// Convention (matches ddx/jx/gx):
//   - TTY default: table (when registered for the command)
//   - Pipe default: JSON
//   - --json: forces JSON on TTY
//   - --jq <gjson>: filters; applied only on the JSON path
package output

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	cliout "github.com/nicolasacchi/clicore/output"
	"github.com/tidwall/gjson"
)

// Limit is the value of the global --limit flag (0 = unset). Set, it caps the
// rows printed. Unset, agent sessions get clicore's default row cap and
// everybody else gets every row.
var Limit int

// NoLimit is set by an explicit --limit 0: every row, also in agent sessions.
var NoLimit bool

// capRows applies the row cap to the rows of an answer: a top-level array, or
// the array under body.items or body in Stape's {body, error} envelope, whose
// other fields stay as they are. A cut is noted on stderr.
func capRows(data []byte) []byte {
	if NoLimit {
		return data
	}
	for _, path := range []string{"body.items", "body"} {
		rows := gjson.GetBytes(data, path)
		if !rows.IsArray() || rows.Index == 0 {
			continue
		}
		capped := cliout.CapAgentArrayFlag([]byte(rows.Raw), Limit, "limit")
		return slices.Concat(data[:rows.Index], capped, data[rows.Index+len(rows.Raw):])
	}
	return cliout.CapAgentArrayFlag(data, Limit, "limit")
}

// PrintData writes data to stdout. Behaviour:
//   - TTY + command has a column map + !jsonMode + no jqFilter → table render
//   - otherwise → JSON (with optional gjson --jq filter)
//
// The command key is "<group>.<leaf>" (e.g. "containers.list").
func PrintData(command string, data []byte, jsonMode bool, jqFilter string) error {
	data = capRows(data)

	useTable := !jsonMode && jqFilter == "" && IsTTY()
	if useTable {
		err := printTable(command, data)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errNoTable) {
			// Real rendering error — surface it
			return err
		}
		// errNoTable: fall through to JSON
	}

	if jqFilter != "" {
		filtered, err := ApplyFilter(data, jqFilter)
		if err != nil {
			return err
		}
		data = filtered
	}
	return printJSON(os.Stdout, data)
}

// ApplyFilter runs a gjson expression against data.
// gjson syntax — NOT real jq. Examples:
//
//	"0.identifier"          first element's identifier
//	"#.identifier"          all identifiers (array)
//	"#.{id:identifier,name:name}"   project per element
func ApplyFilter(data []byte, expr string) ([]byte, error) {
	res := gjson.GetBytes(data, expr)
	if !res.Exists() {
		// Return JSON null for missing paths (matches ddx behavior)
		return []byte("null"), nil
	}
	return []byte(res.Raw), nil
}

func printJSON(w io.Writer, data []byte) error {
	// Re-indent for readability when output goes to a TTY
	if isTTY(w) {
		var pretty bytes
		if err := jsonIndent(&pretty, data); err == nil {
			_, err := fmt.Fprintln(w, pretty.String())
			return err
		}
	}
	_, err := w.Write(append(data, '\n'))
	return err
}

// IsTTY returns true when stdout is a terminal (pipes/redirects -> false).
func IsTTY() bool { return isTTY(os.Stdout) }

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	return (stat.Mode() & os.ModeCharDevice) != 0
}

// --- thin wrappers to avoid an extra import in the test surface ---

type bytes struct{ buf []byte }

func (b *bytes) Write(p []byte) (int, error) { b.buf = append(b.buf, p...); return len(p), nil }
func (b *bytes) String() string              { return string(b.buf) }

func jsonIndent(dst *bytes, src []byte) error {
	var v any
	if err := json.Unmarshal(src, &v); err != nil {
		return err
	}
	enc := json.NewEncoder(dst)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
