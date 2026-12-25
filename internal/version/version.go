/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package version

import (
	"fmt"
	"strings"
)

// Version is the version of hibernator, injected at build time via ldflags.
var Version = "dev"

// CommitHash is the git commit hash, injected at build time via ldflags.
var CommitHash = "unknown"

// GetVersion returns the full version string.
func GetVersion() string {
	if !strings.HasPrefix(Version, "v") {
		return fmt.Sprintf("%s (%s)", Version, CommitHash)
	}

	return fmt.Sprintf("v%s (%s)", Version, CommitHash)
}

// DisplayVersion returns the formatted display version for UI/API consumers
// (e.g. "v1.13.0" for release builds or "dev" for local/development builds).
func DisplayVersion() string {
	return FormatDisplayVersion(Version)
}

// FormatDisplayVersion normalizes a raw version string for display.
// Semver-like values receive a single "v" prefix; "dev" and empty/unknown values
// return "dev".
func FormatDisplayVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || strings.EqualFold(v, "dev") || strings.EqualFold(v, "unknown") {
		return "dev"
	}
	if strings.HasPrefix(v, "v") {
		return v
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}
