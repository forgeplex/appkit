package gen

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSelectConsumerMethodsFromGeneratedContract(t *testing.T) {
	for _, tc := range []struct {
		name, service string
		want          []ConsumerMethod
	}{
		{"contract.yaml", "Service", []ConsumerMethod{
			{Name: "Greet", Request: "GreetRequest", Response: "GreetReply"},
			{Name: "Stats", Response: "StatsReply"},
			{Name: "Reset", Request: "ResetRequest"},
			{Name: "Ping"},
		}},
		{"contract_v2.yaml", "ServiceV2", []ConsumerMethod{{Name: "Ping", Request: "PingRequestV2", Response: "PingResponseV2"}}},
	} {
		t.Run(tc.service, func(t *testing.T) {
			src, err := os.ReadFile("testdata/" + tc.name)
			if err != nil {
				t.Fatal(err)
			}
			files, err := RenderContractSource(tc.name, src)
			if err != nil {
				t.Fatal(err)
			}
			files["malformed_test.go"] = nil
			var names []string
			for _, m := range tc.want {
				names = append(names, m.Name)
			}
			got, err := SelectConsumerMethods(files, tc.service, names)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatal(got, err)
			}
			if _, err := SelectConsumerMethods(files, tc.service, []string{"Watch"}); err == nil || !strings.Contains(err.Error(), "Watch") {
				t.Fatal(err)
			}
		})
	}
}

func TestConsumerInterfaceAmbiguity(t *testing.T) {
	const prefix = "package stock\nimport \"context\"\n"
	const base = "type Service interface{Fetch(context.Context) error}"
	for _, tc := range []struct{ src, extra, want string }{
		{base, base, "Service 声明存在歧义"},
		{"type Service interface{Fetch(context.Context) error; Fetch(context.Context) error}", "", "Fetch 存在歧义"},
		{"type Service interface{Embedded}", "", "不支持嵌入"},
		{"type Service = Other", "", "具名"},
		{"type Service interface{Fetch(context.Context, Missing) error}", "", "导出 DTO"},
		{"type Service interface{Fetch(context.Context, chan Reply) error}", "", "导出 DTO"},
		{"type Service interface{Fetch(context.Context, string, Sender) error}", "", "签名不支持"},
		{"type Service interface{Other(context.Context) error}", "type ServiceV2 interface{Fetch(context.Context) error}", "Service 不含方法 Fetch"},
	} {
		got, err := SelectConsumerMethods(map[string][]byte{"service.go": []byte(prefix + tc.src), "more.go": []byte(prefix + tc.extra)}, "Service", []string{"Fetch"})
		if err == nil || got != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q; got %v, %v", tc.want, got, err)
		}
	}
}

// A selected method must not expose the original service again through its
// response, either directly or hidden behind an exported "DTO" identifier.
func TestConsumerDTOEvidence(t *testing.T) {
	const prefix = `package stock
import "context"
type Service interface {
    Lookup(context.Context,Request)(Result,error)
    Extra(context.Context) error
}
`
	const plain = "type Request struct{}\ntype Result struct{}\n"
	for _, decl := range []string{
		"type Result = Service",
		"type Result func() Service",
		"type Result interface{ Extra(context.Context) error }",
		"type Result[T any] struct{Value T}",
		"type Result struct{Service}",
		"type Result struct{Next []Item}; type Item struct{API Service}",
		"type Result struct{Next *Result}",
		"type Result struct{Run func() Service}",
		"type Result struct{Data any}",
		"type Result struct{Data foreign.Service}",
	} {
		src := prefix + "type Request struct{}\n" + decl + "\n"
		if m, err := SelectConsumerMethods(map[string][]byte{"stock.go": []byte(src)}, "Service", []string{"Lookup"}); err == nil || m != nil || !strings.Contains(err.Error(), "导出 DTO") {
			t.Errorf("accepted %s: %v %v", decl, m, err)
		}
	}
	for _, src := range []string{
		strings.Replace(prefix+plain, "(Result,error)", "(Service,error)", 1),
		strings.Replace(prefix+plain, "Context,Request", "Context,Service", 1),
		prefix + plain + "type error = Service\n",
	} {
		if m, err := SelectConsumerMethods(map[string][]byte{"stock.go": []byte(src)}, "Service", []string{"Lookup"}); err == nil || m != nil || !strings.Contains(err.Error(), "未核验") {
			t.Errorf("accepted %s: %v %v", src, m, err)
		}
	}
	const shapes = `package stock
import ("time"; refs "github.com/forgeplex/appkit/refs")
type Request struct{ID *string; Labels map[string]string}
type Result struct{A []Item; B *Item; C struct{ID string}}
type Item struct{At time.Time; Values []refs.Values; N int64; Ready bool}
`
	if m, err := SelectConsumerMethods(map[string][]byte{"api.go": []byte(prefix), "shapes.go": []byte(shapes)}, "Service", []string{"Lookup"}); err != nil || len(m) != 1 {
		t.Fatal(m, err)
	}
}

func TestConsumerBuildConditions(t *testing.T) {
	const contract = "package stock\nimport \"context\"\ntype Service interface{Fetch(context.Context)(Data,error)}\n"
	const dto = "package stock\ntype Data struct{ID string}\n"
	for _, files := range []map[string][]byte{
		{"service.go": []byte("//go:build ignore\n\n" + contract), "dto.go": []byte(dto)},
		{"service_linux.go": []byte(contract), "dto.go": []byte(dto)},
		{"service.go": []byte(contract), "dto_arm64.go": []byte(dto)},
		{"service.go": []byte(contract), "dto.go": []byte("// +build feature\n\n" + dto)},
		{"service.go": []byte(contract), "dto.go": []byte(dto), "extra_linux.go": []byte(dto)},
	} {
		if m, err := SelectConsumerMethods(files, "Service", []string{"Fetch"}); err == nil || m != nil || !strings.Contains(err.Error(), "未核验") {
			t.Errorf("conditional declaration accepted: %v %v", m, err)
		}
	}
	// Build-specific declarations unrelated to the selected method cannot
	// change its scope. A hidden file is never evidence on any platform.
	files := map[string][]byte{"service.go": []byte(contract), "dto.go": []byte(dto), "unused_linux.go": []byte("package stock\ntype Other struct{}"), "_other.go": []byte(contract)}
	if m, err := SelectConsumerMethods(files, "Service", []string{"Fetch"}); err != nil || len(m) != 1 {
		t.Fatal(m, err)
	}
}
