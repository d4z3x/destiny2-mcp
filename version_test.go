package main

import "testing"

func TestVersionRequested(t *testing.T) {
	for _, a := range [][]string{{"--version"}, {"-version"}, {"-v"}, {"version"}, {"--version", "extra"}} {
		if !versionRequested(a) {
			t.Errorf("%v should request the version", a)
		}
	}
	for _, a := range [][]string{nil, {}, {"auth"}, {"--help"}, {"auth", "--version"}} {
		if versionRequested(a) {
			t.Errorf("%v should not request the version", a)
		}
	}
}

func TestBuildVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })

	version = "v1.2.3"
	if buildVersion() != "v1.2.3" || versionLine() != "destiny2-mcp v1.2.3" {
		t.Fatalf("ldflags value ignored: %q", versionLine())
	}
	// Unset: falls back to build info, which in a test binary is "dev" or a module version, never empty.
	version = ""
	if buildVersion() == "" {
		t.Fatal("empty version")
	}
}
