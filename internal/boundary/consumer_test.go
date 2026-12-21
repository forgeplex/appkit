package boundary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/ruleset"
)

func TestConsumerMethodBoundary(t *testing.T) {
	const module = "github.com/forgeplex/domain-stock/contract"
	const stock = `package api
import "context"
type Input struct{}
type Output struct{}
type Service interface {
 Fetch(context.Context,Input)(Output,error)
 Lookup(context.Context) error
}
`
	const full = "type: Service, field: Stock"
	const one = full + ", methods: [Fetch]"
	const two = full + ", methods: [Fetch, Lookup]"
	cache := contracttest.New(t)
	makeCheckout := func(consume, version, source string) string {
		t.Helper()
		d := checkout(t)
		config := decl + "packages:\n- path: " + module + "/api\n"
		if consume != "" {
			config += "  consumes: [{" + consume + "}]\n"
		}
		write(t, d, ".appkit.yml", config)
		write(t, d, "go.mod", mod+"require "+module+" "+version+"\n")
		cache.Pin(t, d, module, version, map[string]string{"api/service.go": source})
		if err := assembly.Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		if _, err := ruleset.SyncPinned(d, "v0.19.0", ctx.ToolCommit); err != nil {
			t.Fatal(err)
		}
		return d
	}
	baseline := makeCheckout(one, "v1.0.0", stock)
	pair := makeCheckout(two, "v1.0.0", stock)
	reordered := makeCheckout(full+", methods: [Lookup, Fetch]", "v1.0.0", stock)
	all := makeCheckout(full, "v1.0.0", stock)
	changed := makeCheckout(one+", name: west, optional: true", "v1.0.0", stock)
	expanded := makeCheckout(one, "v1.1.0", strings.Replace(stock, " Lookup", " Added(context.Context) error\n Lookup", 1))
	signature := makeCheckout(one, "v1.2.0", strings.Replace(stock, "(context.Context,Input)", "(context.Context)", 1))
	none := makeCheckout("", "v1.0.0", stock)
	// Independent policy evaluation has no compiler, no Git and no network.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOPROXY", "off")
	for _, tc := range []struct{ before, after, expect string }{
		{pair, reordered, ""},
		{none, baseline, "新增消费 Stock"},
		{baseline, none, "移除消费 Stock"},
		{baseline, pair, "新增方法 Lookup"},
		{pair, baseline, "收窄移除方法 Lookup"},
		{all, baseline, "收窄全服务"},
		{baseline, all, "扩大至全服务"},
		{baseline, changed, "更换实例 默认 → name=west"},
		{baseline, expanded, "固定契约 v1.1.0"},
		{baseline, signature, "签名变化 .appkit.yml:7 Fetch(context.Context, Input) (Output, error) → .appkit.yml:7 Fetch(context.Context) (Output, error)"},
	} {
		report, err := Compare(ctx, tc.before, tc.after)
		if err != nil {
			t.Fatalf("%q: %v", tc.expect, err)
		}
		if tc.expect == "" {
			if report.Require("") != nil || len(report.Changes) != 0 || report.Digest != "" {
				t.Fatal(report)
			}
			continue
		}
		text := strings.Join(report.Changes, "\n")
		if !strings.Contains(text, tc.expect) || report.Require("") == nil || report.Require(report.Digest) != nil {
			t.Fatalf("missing %q in %s", tc.expect, text)
		}
		if tc.after == expanded && (strings.Contains(text, "Added") || strings.Contains(text, "新增方法")) {
			t.Fatal(text)
		}
	}
	// No metadata from an unchecked extracted directory may replace the zip.
	if err := os.Remove(filepath.Join(string(cache), "cache/download", module, "@v/v1.0.0.zip")); err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(ctx, all, baseline); err == nil || !strings.Contains(err.Error(), "候选: .appkit.yml:7") || !strings.Contains(err.Error(), "未核验") {
		t.Fatal(err)
	}
}
