/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package version

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ardikabs/hibernator/internal/version"
)

const (
	githubAPIURL     = "https://api.github.com/repos/ardikabs/hibernator/releases"
	httpTimeout      = 3 * time.Second
	installScriptURL = "https://hibernator.ardikabs.com/install-cli.sh"
)

// Release represents a GitHub release
type Release struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// Checker handles version checking
type Checker struct {
	client  *http.Client
	current string
	apiURL  string
}

// NewChecker creates a new version checker using an HTTP client from the
// central httpclient factory. It panics if client is nil.
func NewChecker(client *http.Client) *Checker {
	if client == nil {
		panic("version: NewChecker requires an HTTP client from the central client factory")
	}
	return &Checker{
		client:  client,
		current: version.GetVersion(),
		apiURL:  githubAPIURL,
	}
}

// CheckForUpdate checks if a newer version is available
// Returns (newerVersion, shouldUpdate, error)
// Errors are silently ignored (returns "", false, nil) to handle offline cases
func (c *Checker) CheckForUpdate(ctx context.Context) (string, bool) {
	// Get current version
	if c.current == "" || strings.HasPrefix(c.current, "dev") {
		// Development build or unknown version, skip check
		return "", false
	}

	// Fetch releases from GitHub
	releases, err := c.fetchReleases(ctx)
	if err != nil {
		// Silently ignore errors (no internet, rate limit, etc.)
		return "", false
	}

	// Find the best version (preferring RC versions)
	latest := c.findBestVersion(releases)
	if latest == "" {
		return "", false
	}

	// Compare versions
	if c.isNewer(latest, c.current) {
		return latest, true
	}

	return "", false
}

// fetchReleases fetches releases from GitHub API
func (c *Checker) fetchReleases(ctx context.Context) ([]Release, error) {
	url := c.apiURL
	if url == "" {
		url = githubAPIURL
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	// Add headers to avoid rate limiting
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	// nolint:errcheck
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github API returned status %d", resp.StatusCode)
	}

	var releases []Release
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, err
	}

	return releases, nil
}

// findBestVersion finds the best version to recommend
// Prefers RC versions over stable versions
func (c *Checker) findBestVersion(releases []Release) string {
	var latestStable, latestRC string
	var stableVersion, rcVersion int

	for _, release := range releases {
		if release.Draft || release.Prerelease {
			continue
		}

		tag := release.TagName
		if tag == "" {
			continue
		}

		// Check if it's an RC version
		if isRCVersion(tag) {
			v := parseVersion(tag)
			if v > rcVersion {
				rcVersion = v
				latestRC = tag
			}
		} else {
			v := parseVersion(tag)
			if v > stableVersion {
				stableVersion = v
				latestStable = tag
			}
		}
	}

	// Prefer RC if available, otherwise use stable
	if latestRC != "" {
		return latestRC
	}
	return latestStable
}

// isRCVersion checks if a version is a release candidate
// Format: vM.m.p-rc.n
func isRCVersion(version string) bool {
	matched, _ := regexp.MatchString(`-rc\.\d+$`, version)
	return matched
}

// parseVersion converts a version string to a comparable integer that orders
// prereleases below their release: v1.2.2 < v1.2.3-rc.1 < v1.2.3-rc.2 < v1.2.3.
// Malformed input yields 0 (never panics, never wins a comparison).
func parseVersion(v string) int {
	// Remove 'v' prefix
	v = strings.TrimPrefix(v, "v")

	// Split off any prerelease suffix (e.g. -rc.1, -beta).
	suffix := ""
	if idx := strings.Index(v, "-"); idx != -1 {
		suffix = v[idx+1:]
		v = v[:idx]
	}

	parts := strings.Split(v, ".")
	if len(parts) < 3 {
		return 0
	}

	// Non-numeric parts are rejected instead of panicking.
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return 0
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return 0
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil || patch < 0 {
		return 0
	}

	base := major*1000000 + minor*1000 + patch
	if suffix == "" {
		// Stable outranks any prerelease of the same base.
		return base*1000 + 999
	}
	if n, ok := strings.CutPrefix(suffix, "rc."); ok {
		if rc, err := strconv.Atoi(n); err == nil && rc >= 0 {
			return base*1000 + min(rc, 998)
		}
	}
	// Unknown prerelease ranks below any rc/stable of the same base.
	return base * 1000
}

// isNewer checks if newVersion is newer than currentVersion
func (c *Checker) isNewer(newVersion, currentVersion string) bool {
	return parseVersion(newVersion) > parseVersion(currentVersion)
}

// FormatUpdateMessage formats the update message
func FormatUpdateMessage(newVersion string) string {
	return fmt.Sprintf(
		"📦 A new version is available: %s\n"+
			"   Current version: %s\n"+
			"   Install with:\n"+
			"   curl -sSL %s | bash -s -- --version %s",
		newVersion,
		version.GetVersion(),
		installScriptURL,
		newVersion,
	)
}
