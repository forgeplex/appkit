package manifest

import (
	"slices"
	"strings"
	"testing"
)

func TestManagedModuleNamespaces(t *testing.T) {
	const doc = "version: 2\nkind: domain\ndomain: sample\nmodule: github.com/exampleorg/services/catalog/v2\n"
	p, err := ParseV2([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Managed("github.com/exampleorg/domain-orders") || p.Managed("github.com/exampleorg-extra/domain-orders") || p.Managed("time") {
		t.Fatal(p.ManagedPrefixes())
	}
	for _, prefix := range []string{"github.com", "github.com/exampleorg/", "github.com/other", "github.com/exampleorg/services", "github.com/exampleorg/services/catalog/v2", "..", "*"} {
		if _, err := ParseV2([]byte(doc + "managedPrefix: " + prefix + "\n")); err == nil {
			t.Errorf("accepted %q", prefix)
		}
	}
	p, err = ParseV2([]byte(strings.Replace(doc, "github.com/exampleorg", "git.example.org/team", 1) + "managedPrefix: git.example.org/team\n"))
	if err != nil || p.ContractModule("git.example.org/team/domain-other/contract/order") != "git.example.org/team/domain-other/contract" {
		t.Fatal(p, err)
	}
}

func TestLintAllowKeepsLocalPrefixAndExactExternalContracts(t *testing.T) {
	const root = "github.com/exampleorg/domain-alpha"
	const own = root + "/contract/catalogv1"
	const other = root + "-two/contract/catalogv1"
	p := Project{Module: root, Packages: []Package{{Path: own}, {Path: other}}}
	got := p.LintAllow()
	if !slices.Contains(got, root+"/") || slices.Contains(got, own+"$") ||
		!slices.Contains(got, other+"$") || slices.Contains(got, other+"/") {
		t.Fatalf("unexpected depguard entries %v", got)
	}
}
