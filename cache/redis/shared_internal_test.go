package redis

import (
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// The default data and version prefixes must be disjoint namespaces: a data
// key for "ver:foo" must never alias the version marker for "foo" (and
// generally any data key must never be a marker for some other key).
func TestDefaultPrefixesAreDisjoint(t *testing.T) {
	t.Parallel()
	st := New(redis.NewClient(&redis.Options{}), Config[string]{TTL: time.Second})
	s := st.(*store[string])

	// Concrete alias from the bug report.
	if s.dataKey("ver:foo") == s.versionKey("foo") {
		t.Fatalf("data key ver:foo aliases version marker for foo: %q", s.dataKey("ver:foo"))
	}

	// Structural check: no data key may equal any version key.
	for _, dataKey := range []string{"ver:foo", "ver:", "", "ver:x:y"} {
		if s.dataKey(dataKey) == s.versionKey(dataKey) {
			t.Fatalf("data key %q collides with marker for the same key", dataKey)
		}
	}
	// Markers must not collide with index keys either (shared top-level root).
	if s.dataKey("x") == s.indexKey("x") {
		t.Fatal("data and index keys collide")
	}
	if s.versionKey("x") == s.indexKey("x") {
		t.Fatal("version and index keys collide")
	}
}
