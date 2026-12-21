// Package frameworkpin defines the release unit shared by upgrade planning,
// dependency diagnostics and the maintainer's isolated comparison.
package frameworkpin

import (
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"golang.org/x/mod/semver"
)

const Root = manifest.Framework

// Paths also supports the alternate root accepted by doctor -modules.
func Paths(root string) []string {
	return []string{root, root + "/cache/redis", root + "/lint"}
}

func Is(path string) bool { return slices.Contains(Paths(Root), path) }

func Role(root, path string) string {
	if path == root {
		return "appkit"
	}
	return strings.TrimPrefix(path, root+"/")
}

func Release(v string) bool {
	return semver.IsValid(v) && semver.Canonical(v) == v && semver.Prerelease(v) == ""
}
