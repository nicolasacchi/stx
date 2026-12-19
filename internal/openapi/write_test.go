package openapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSpec_DryRunWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.json")
	msg, err := WriteSpec(path, []byte(`{"a":1}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("dry-run created the file (stat err=%v)", err)
	}
	if !strings.Contains(msg, "would write 7 bytes to "+path) {
		t.Fatalf("message does not say what would be written: %q", msg)
	}
}

func TestWriteSpec_Writes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.json")
	if _, err := WriteSpec(path, []byte(`{"a":1}`), false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != `{"a":1}` {
		t.Fatalf("got %q, %v", got, err)
	}
}
