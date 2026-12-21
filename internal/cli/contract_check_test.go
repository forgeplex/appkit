package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContractCheckJSON(t *testing.T) {
	base, err := os.ReadFile("../gen/testdata/contract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "old.yaml")
	candidate := filepath.Join(dir, "new.yaml")
	if err := os.WriteFile(old, base, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, breaking := range []bool{false, true} {
		data := base
		if breaking {
			data = []byte(strings.Replace(string(base), "path: /greet", "path: /other", 1))
		}
		if err := os.WriteFile(candidate, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var out, diagnostics bytes.Buffer
		err := contractCheck([]string{"-base", old, "-candidate", candidate}, &out, &diagnostics)
		var result agentResult
		if jsonErr := json.Unmarshal(out.Bytes(), &result); jsonErr != nil {
			t.Fatal(jsonErr)
		}
		if result.OK == breaking || result.Command != "contract-check" || diagnostics.Len() != 0 {
			t.Fatalf("wrong result: %s %v", out.String(), err)
		}
		if breaking {
			var exit *agentExit
			if !errors.As(err, &exit) || exit.code != 3 || result.Error == nil || result.Error.Code != "contract_incompatible" || !strings.Contains(out.String(), `"issues"`) {
				t.Fatalf("wrong failure: %s %v", out.String(), err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestContractCheckV2JSON(t *testing.T) {
	base, err := os.ReadFile("../gen/testdata/contract_v2.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "old-v2.yaml")
	candidate := filepath.Join(dir, "new-v2.yaml")
	if err := os.WriteFile(old, base, 0o600); err != nil {
		t.Fatal(err)
	}
	next := []byte(strings.Replace(string(base), "cursor_field: event_id", "cursor_field: event", 1))
	if err := os.WriteFile(candidate, next, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	err = contractCheck([]string{"-base", old, "-candidate", candidate}, &out, &diagnostics)
	var result agentResult
	if jsonErr := json.Unmarshal(out.Bytes(), &result); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	var exit *agentExit
	if !errors.As(err, &exit) || exit.code != 3 || result.OK || result.Command != "contract-check" || result.Error == nil || result.Error.Code != "contract_incompatible" || !strings.Contains(out.String(), "cursor_mapping_changed") || diagnostics.Len() != 0 {
		t.Fatalf("wrong V2 result: %s %v", out.String(), err)
	}
}

func TestContractCheckDirections(t *testing.T) {
	base, err := os.ReadFile("../gen/testdata/contract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "private-source")
	next := filepath.Join(dir, "private-candidate")
	if err := os.WriteFile(old, base, 0o600); err != nil {
		t.Fatal(err)
	}
	added := bytes.Replace(base, []byte("    response:"), []byte("      - {name: locale, type: string}\n    response:"), 1)
	for _, tc := range []struct {
		name       string
		data       []byte
		directions bool
		exit       int
		code       string
	}{
		{"default still permits optional request", added, false, 0, ""},
		{"optional scalar", added, true, 3, "contract_direction_risk"},
		{"same document", base, true, 0, ""},
		{"not RPC", []byte("version: 1\noperations: []\n"), true, 3, "contract_unverified"},
		{"malformed", []byte("version: private-value"), true, 1, "operation_failed"},
		{"absent", nil, true, 1, "operation_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := next
			if tc.data == nil {
				candidate += "-missing"
			} else if err := os.WriteFile(next, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-base", old, "-candidate", candidate}
			if tc.directions {
				args = append(args, "-directions")
			}
			var out, diagnostics bytes.Buffer
			err := contractCheck(args, &out, &diagnostics)
			var exit *agentExit
			if (tc.exit == 0 && err != nil) || (tc.exit != 0 && (!errors.As(err, &exit) || exit.code != tc.exit)) {
				t.Fatalf("unexpected exit %v, %s", err, &out)
			}
			var result struct {
				OK    bool
				Error *agentFailure
				Data  *struct {
					Runtime    string
					Directions []struct {
						Client, Server string
						Issues         []struct{ Location, Reason string }
					}
				}
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || diagnostics.Len() != 0 || strings.Contains(out.String(), "private-") || result.OK != (tc.exit == 0) {
				t.Fatalf("unexpected result %s, %s, %v", &out, &diagnostics, err)
			}
			if tc.exit != 0 && (result.Error == nil || result.Error.Code != tc.code) {
				t.Fatalf("unexpected failure %s", &out)
			}
			if !tc.directions || tc.exit == 1 {
				if result.Data != nil {
					t.Fatalf("unexpected report %s", &out)
				}
				return
			}
			if result.Data == nil || result.Data.Runtime != "not_verified" || len(result.Data.Directions) != 2 {
				t.Fatalf("missing runtime qualification %s", &out)
			}
			if tc.code == "contract_direction_risk" {
				a, b := result.Data.Directions[0], result.Data.Directions[1]
				if len(a.Issues) != 0 || b.Client != "candidate" || b.Server != "base" || len(b.Issues) != 1 || b.Issues[0].Location != "methods.Greet.request.locale" || b.Issues[0].Reason != "unknown_request_field_if_sent" {
					t.Fatalf("wrong direction %s", &out)
				}
			}
		})
	}
}
