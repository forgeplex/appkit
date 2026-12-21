package gosource

import "testing"

func TestClassify(t *testing.T) {
	for _, tt := range []struct {
		name, src            string
		ignored, conditional bool
	}{
		{"api.go", "package p", false, false},
		{"linux.go", "package p", false, false},
		{"api.gen.go", "package p\nvar s = \"//go:build ignore\"", false, false},
		{".api.go", "", true, false},
		{"_api.go", "", true, false},
		{"api_test.go", "", true, false},
		{"api_darwin.go", "package p", false, true},
		{"api_linux_amd64.go", "package p", false, true},
		{"api_arm64.go", "package p", false, true},
		{"api.go", "//go:build ignore\n\npackage p", false, true},
		{"api.go", "// +build example\n\npackage p", false, true},
		{"api.go", "package p\nimport \"C\"", false, true},
	} {
		if ignore, cond := Classify(tt.name, []byte(tt.src)); ignore != tt.ignored || cond != tt.conditional {
			t.Errorf("%s %q: ignored=%t conditional=%t", tt.name, tt.src, ignore, cond)
		}
	}
}
