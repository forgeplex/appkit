package cli

import (
	"runtime/debug"
	"testing"
)

func TestLocalBuildVersion(t *testing.T) {
	const pseudo = "v0.19.1-0.20261212112814-a6e3365bd24c"
	for _, tc := range []struct {
		version string
		vcs     bool
		want    string
	}{
		{pseudo, true, "(devel)"}, {pseudo + "+dirty", true, "(devel)"}, {pseudo, false, pseudo}, {"v0.19.0", true, "v0.19.0"}, {"v0.19.0", false, "v0.19.0"},
	} {
		build := &debug.BuildInfo{Main: debug.Module{Path: "github.com/forgeplex/appkit", Version: tc.version}}
		if tc.vcs {
			build.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: "a6e3365bd24c721d4836ce623b688217366a9573"}}
		}
		if got := buildVersion(build); got != tc.want {
			t.Errorf("%v got %q", tc, got)
		}
	}
}
