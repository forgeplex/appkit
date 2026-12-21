// Package gosource identifies source files that can provide portable static
// evidence. It never consults the host build tags or reads a checkout.
package gosource

import (
	"bytes"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"strconv"
	"strings"
)

// Classify separates files Go always ignores from platform-, tag- and
// cgo-dependent files. The caller still parses the source for syntax errors.
func Classify(baseName string, data []byte) (ignored, conditional bool) {
	if !strings.HasSuffix(baseName, ".go") || strings.HasSuffix(baseName, "_test.go") || strings.HasPrefix(baseName, ".") || strings.HasPrefix(baseName, "_") {
		return true, false
	}
	// Let Go recognize OS and architecture suffixes. An empty GOOS and
	// GOARCH match no platform, even when inspecting the runner's OS.
	ctx := build.Context{OpenFile: func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("package p\n")), nil
	}}
	if ok, err := ctx.MatchFile("", baseName); err != nil || !ok {
		return false, true
	}
	header, err := parser.ParseFile(token.NewFileSet(), baseName, bytes.NewReader(data), parser.ImportsOnly|parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return false, true
	}
	for _, group := range header.Comments {
		if group.Pos() >= header.Package {
			break
		}
		for _, c := range group.List {
			if constraint.IsGoBuild(c.Text) || constraint.IsPlusBuild(c.Text) {
				return false, true
			}
		}
	}
	for _, imp := range header.Imports {
		if name, _ := strconv.Unquote(imp.Path.Value); name == "C" {
			return false, true
		}
	}
	return false, false
}
