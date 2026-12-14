package pipewisp

// This file resolves the reported build version and renders --version output.

import (
	"io"
	"regexp"
	"runtime/debug"
)

// version is populated for release builds with -ldflags -X github.com/zaubermaerchen/pipewisp/internal/pipewisp.version=....
var version string

// Go's pseudo-version grammar has no-base, post-release, and
// post-prerelease forms. Keep its revision and build metadata portions aligned
// with the toolchain while leaving ordinary semantic versions eligible.
var goPseudoVersionPattern = regexp.MustCompile(`^v[0-9]+\.(0\.0-|\d+\.\d+-([^+]*\.)?0\.)\d{14}-[A-Za-z0-9]+(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func resolveVersion(linkerVersion string, buildInfo *debug.BuildInfo, buildInfoOK bool) string {
	if linkerVersion != "" {
		return linkerVersion
	}
	if buildInfoOK && buildInfo != nil && buildInfo.Main.Version != "" && buildInfo.Main.Version != "(devel)" && !isVCSModified(buildInfo) && !isPseudoVersion(buildInfo.Main.Version) {
		return buildInfo.Main.Version
	}
	return "devel"
}

func isPseudoVersion(value string) bool {
	return goPseudoVersionPattern.MatchString(value)
}

func isVCSModified(buildInfo *debug.BuildInfo) bool {
	if buildInfo == nil {
		return false
	}
	for _, setting := range buildInfo.Settings {
		if setting.Key == "vcs.modified" && setting.Value == "true" {
			return true
		}
	}
	return false
}

func currentVersion() string {
	buildInfo, ok := debug.ReadBuildInfo()
	return resolveVersion(version, buildInfo, ok)
}

func printVersion(out io.Writer) error {
	return writeChunk(out, []byte("pipewisp "+currentVersion()+"\n"))
}
