// Package openapi holds the vendored Stape OpenAPI spec and the helper used by
// the spec refresh script.
package openapi

import (
	"fmt"
	"os"
)

// WriteSpec stores data at path. With dryRun set it writes nothing and returns
// a message saying what would be written.
func WriteSpec(path string, data []byte, dryRun bool) (string, error) {
	if dryRun {
		return fmt.Sprintf("--dry-run: would write %d bytes to %s, no changes made", len(data), path), nil
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %s (%d bytes)", path, len(data)), nil
}
