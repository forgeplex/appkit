package boundary

import (
	"strconv"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
)

func TestErrorBaselineApproval(t *testing.T) {
	mk := func(count int) string {
		t.Helper()
		root := checkout(t)
		write(t, root, ".appkit.yml", decl+"errorCodes: baseline\n")
		write(t, root, assembly.APIFile, "version: 1\noperations: []\nerrors:\n  - {code: SAMPLE_PRESENT, status: 409, message: conflict}\n")
		if err := assembly.Generate(t.Context(), root, false); err != nil {
			t.Fatal(err)
		}
		const call = "_ = e.New(\"SAMPLE_UNLISTED\",400,\"sample\")\n"
		write(t, root, "internal/alpha/logic.go", "package alpha\nimport e \"github.com/forgeplex/appkit/apperr\"\nfunc f(){\n"+strings.Repeat(call, count)+"}\n")
		write(t, root, archcheck.ErrorBaselineFile, `{"version":1,"entries":[{"file":"internal/alpha/logic.go","kind":"undeclared","code":"SAMPLE_UNLISTED","status":400,"count":`+strconv.Itoa(count)+`}]}`)
		// Both snapshots pass ordinary checks with their own inventories.
		vs, err := archcheck.Run(root)
		if err != nil || len(vs) > 0 {
			t.Fatal(err, vs)
		}
		return root
	}
	base, candidate := mk(1), mk(2)
	compare := func(want, approval string) string {
		t.Helper()
		r, err := Compare(ctx, base, candidate)
		if err != nil || r.Require(approval) == nil || r.Require(r.Digest) != nil || !strings.Contains(strings.Join(r.Changes, "\n"), want) {
			t.Fatal(want, r, err)
		}
		return r.Digest
	}
	digest := compare(archcheck.ErrorBaselineFile, "")
	write(t, candidate, ".appkit.yml", decl+"errorCodes: strict\n")
	next := compare("errorCodes", digest)
	write(t, candidate, ".appkit.yml", decl)
	compare("errorCodes", next)
}
