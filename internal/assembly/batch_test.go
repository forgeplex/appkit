package assembly

import "testing"

func TestDrainBelongsToHostPorts(t *testing.T) {
	const path = "github.com/forgeplex/appkit/job/batch"
	if !(roles{ports: true}).supportsImport(path) || (roles{domain: true}).supportsImport(path) || (roles{ports: true}).supportsImport(path+"/extra") {
		t.Fatal("batch ownership")
	}
}
