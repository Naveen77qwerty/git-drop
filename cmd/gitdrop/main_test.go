package main

import (
	"runtime/debug"
	"testing"
)

func TestDescribeBuild(t *testing.T) {
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "a45f72671aa8c4dfdd2c684b50db4304e60bdbc6"}
	cases := []struct {
		settings []debug.BuildSetting
		want     string
	}{
		{nil, "dev"},
		{[]debug.BuildSetting{rev, {Key: "vcs.modified", Value: "false"}}, "dev (a45f726)"},
		{[]debug.BuildSetting{rev, {Key: "vcs.modified", Value: "true"}}, "dev (a45f726, modified)"},
	}
	for _, tc := range cases {
		if got := describeBuild("dev", tc.settings); got != tc.want {
			t.Errorf("describeBuild(%v) = %q, want %q", tc.settings, got, tc.want)
		}
	}
}
