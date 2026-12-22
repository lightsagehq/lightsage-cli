package customcli

import (
	"errors"
	"fmt"
	"os"

	generatedcli "github.com/lightsagehq/lightsage-cli/internal/cli"
)

// Main runs the CLI and exits with its code on an error. Empty values keep the defaults.
func Main(version, buildTime string) {
	if version != "" {
		generatedcli.Version = version
	}
	if buildTime != "" {
		generatedcli.BuildTime = buildTime
	}

	if err := Execute(); err != nil {
		var rendered interface{ Rendered() bool }
		if !errors.As(err, &rendered) || !rendered.Rendered() {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(ExitCode(err))
	}
}
