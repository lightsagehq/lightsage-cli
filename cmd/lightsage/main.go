// Package main is the binary `go install` builds; releases build cmd/lightsage-shaped. Both run customcli.Main.
package main

import "github.com/lightsagehq/lightsage-cli/internal/customcli"

// version and buildTime can be set at build time using Go linker flags.
var version string
var buildTime string

func main() {
	customcli.Main(version, buildTime)
}
