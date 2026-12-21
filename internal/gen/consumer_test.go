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
