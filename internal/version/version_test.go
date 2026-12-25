/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package version

import "testing"

func TestFormatDisplayVersion(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: "", want: "dev"},
		{raw: "  ", want: "dev"},
		{raw: "dev", want: "dev"},
		{raw: "DEV", want: "dev"},
		{raw: "unknown", want: "dev"},
		{raw: "1.13.0", want: "v1.13.0"},
		{raw: "v1.13.0", want: "v1.13.0"},
		{raw: "1.13.0-rc.1", want: "v1.13.0-rc.1"},
		{raw: "custom-build", want: "custom-build"},
	}

	for _, tc := range tests {
		if got := FormatDisplayVersion(tc.raw); got != tc.want {
			t.Errorf("FormatDisplayVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
