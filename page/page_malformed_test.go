package page_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/page"
)

// Malformed percent-encoding in any query param must be rejected with 422
// instead of being silently dropped by r.URL.Query() (which would turn
// ?limit=%zz into the default limit and ?cursor=%zz into an empty cursor).
func TestParseRejectsMalformedPercentEncoding(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		query string
	}{
		{name: "malformed limit", query: "?limit=%zz"},
		{name: "malformed cursor", query: "?cursor=%zz"},
		{name: "malformed unrelated param", query: "?limit=20&foo=%zz"},
		{name: "malformed bare percent", query: "?limit=100%"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodGet, "/things"+tc.query, nil)
			_, err := page.Parse(r)
			if err == nil {
				t.Fatalf("Parse(%s) must reject malformed percent-encoding", tc.query)
			}
			if !apperr.Is(err, apperr.CodeInvalidArgument) {
				t.Fatalf("error code = %v, want INVALID_ARGUMENT", err)
			}
			if apperr.From(err).Status() != 422 {
				t.Fatalf("status = %d, want 422", apperr.From(err).Status())
			}
		})
	}
}

// Valid percent-encoding must still parse.
func TestParseAcceptsValidPercentEncoding(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/things?limit=20&cursor=%C2%A3", nil)
	p, err := page.Parse(r)
	if err != nil {
		t.Fatal(err)
	}
	if p.Limit != 20 {
		t.Fatalf("Limit = %d, want 20", p.Limit)
	}
	if p.Cursor != "£" {
		t.Fatalf("Cursor = %q, want £", p.Cursor)
	}
}

// Trim with a non-positive limit must not panic on nonempty rows.
func TestTrimWithNonPositiveLimitDoesNotPanic(t *testing.T) {
	t.Parallel()
	mk := func(n int) []row {
		rows := make([]row, 0, n)
		for range n {
			rows = append(rows, row{ID: "x"})
		}
		return rows
	}
	for _, tc := range []struct {
		name  string
		rows  int
		limit int
	}{
		{name: "zero limit with rows", rows: 3, limit: 0},
		{name: "negative limit with rows", rows: 3, limit: -2},
		{name: "zero limit with no rows", rows: 0, limit: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			items, next := page.Trim(mk(tc.rows), tc.limit)
			if len(items) != 0 {
				t.Errorf("len(items) = %d, want 0", len(items))
			}
			if next != nil {
				t.Errorf("next = %v, want nil", next)
			}
		})
	}
}
