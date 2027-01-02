package manifest

import "testing"

func TestVersionedContractOwner(t *testing.T) {
	p := Project{Module: "github.com/forgeplex/shop"}
	const root = "github.com/forgeplex/domain-catalog/"
	for suffix, want := range map[string]string{"v2/contract/items": root + "v2/contract", "contract/v2": root + "contract", "v1/contract/items": "", "v02/contract/items": "", "public/contract/items": "", "v2/public/contract/items": ""} {
		if got := p.ContractModule(root + suffix); got != want {
			t.Errorf("%s: got %q want %q", suffix, got, want)
		}
	}
}
