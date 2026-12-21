package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/viz"
)

func TestReportEventPolicy(t *testing.T) {
	inv := viz.EventInventory{Host: "shop", Targets: []string{"shop"}, Domains: []string{"catalog", "billing"}, Entries: []viz.EventEntry{
		{Domain: "catalog", Target: "shop", Kind: "publish", Source: "publish.go:11", Declaration: "contract.yaml:9", Version: "v0.8.0", Topic: "item.created", Workers: "enabled", ContractEvidence: "verified", Fields: []gen.EventField{}},
	}}
	path := filepath.Join(t.TempDir(), "events.yaml")
	const policy = `version: 1
host: shop
requirements:
  - target: shop
    producer: catalog
    topic: item.created
    version: v0.8.0
`
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	for _, invalid := range []string{"", "untrusted: confidential"} {
		if invalid != "" {
			if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
				t.Fatal(err)
			}
		}
		out.Reset()
		if err := reportEventPolicy(&out, inv, path, true, now); err == nil || strings.Contains(err.Error(), path) || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "\"error\"") || strings.Contains(out.String(), "confidential") || strings.Contains(out.String(), path) {
			t.Fatal(err, out.String())
		}
	}
	for _, machine := range []bool{true, false} {
		for _, tc := range []struct {
			rule    string
			failure bool
		}{
			{"    subscribers: [{name: billing.Save, version: v0.1.0}]", true},
			{"    noConsumerReason: reviewed choice", false},
			{"    external: [{name: partner, proof: confidential, until: '2027-01-01T00:00:00Z'}]", false},
		} {
			if err := os.WriteFile(path, []byte(policy+tc.rule), 0600); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			err := reportEventPolicy(&out, inv, path, machine, now)
			var status *agentExit
			if (err != nil) != tc.failure || err != nil && (!errors.As(err, &status) || status.code != 1) || machine && !json.Valid(out.Bytes()) || strings.Contains(out.String(), "confidential") || strings.Contains(out.String(), path) || strings.Contains(out.String(), "subscriber_missing") != tc.failure {
				t.Fatal(err, out.String())
			}
		}
	}
}
