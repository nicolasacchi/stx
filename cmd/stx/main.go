package main

import (
	"os"

	"github.com/nicolasacchi/stx/internal/commands"
)

var version = "dev"

func main() {
	commands.SetVersion(version)
	if err := commands.Execute(); err != nil {
		os.Exit(commands.ReportError(err, os.Stdout, os.Stderr))
	}
}
