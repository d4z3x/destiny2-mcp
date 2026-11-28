package main

import "runtime/debug"

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
var version string

// buildVersion returns the release version: the ldflags value if set, else the module version recorded by
// `go install ...@vX.Y.Z`, else "dev" (a local build).
func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func versionLine() string { return "destiny2-mcp " + buildVersion() }

// versionRequested reports whether the first command-line argument asks for the version.
func versionRequested(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "--version", "-version", "-v", "version":
		return true
	}
	return false
}
