package docker

import (
	"os"
	"regexp"
	"runtime/debug"
	"strings"
)

const (
	RuntimeImageRepo = "ghcr.io/lightsagehq/lightsage-runtime"
	BoxHome          = "/home/node"
	BoxWorkdir       = "/workspace"
)

const devTag = "0.0.0"

// ImageTag is the runtime image version this CLI runs; releases set it with -ldflags.
var ImageTag = devTag

var releaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

func DefaultImage() string {
	module := ""
	if info, ok := debug.ReadBuildInfo(); ok {
		module = info.Main.Version
	}
	return RuntimeImageRepo + ":" + imageTag(ImageTag, module)
}

// imageTag uses the module version when -ldflags set no tag, as with `go install ...@v1.2.3`.
// Commits between releases have no image of their own, so they keep the development tag.
func imageTag(stamped, module string) string {
	if stamped == devTag && releaseVersion.MatchString(module) {
		return strings.TrimPrefix(module, "v")
	}
	return stamped
}

// RuntimeImage is the image each run starts from; LIGHTSAGE_IMAGE overrides it.
func RuntimeImage(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv("LIGHTSAGE_IMAGE")); v != "" {
		return v
	}
	return DefaultImage()
}
