package runtimeinput

import (
	"bytes"
	"testing"
	"time"
)

func TestSources(t *testing.T) {
	now := time.Unix(1, 2)
	s := Fixture(func() time.Time { return now }, bytes.NewReader(make([]byte, 17)))
	if s.Now() != now.UTC() {
		t.Fatal(s.Now())
	}
	if id, err := s.ID(); err != nil || id != "00000000-0000-4000-8000-000000000000" {
		t.Fatal(id, err)
	}
	b := []byte{1, 2}
	if s.Random(b) == nil || !bytes.Equal(b, []byte{0, 0}) {
		t.Fatal(b)
	}
	if id, err := s.ID(); err == nil || id != "" {
		t.Fatal(id, err)
	}
	var live Sources
	if id, err := live.ID(); err != nil || len(id) != 36 || id[14] != '4' || live.Now().Location() != time.UTC {
		t.Fatal(id, err)
	}
}

func TestIndex(t *testing.T) {
	s := Fixture(time.Now, bytes.NewReader([]byte{3, 2}))
	for _, bad := range []int{-1, 0} {
		if _, err := s.Index(bad); err == nil {
			t.Fatal(bad)
		}
	}
	if v, err := s.Index(1); err != nil || v != 0 {
		t.Fatal(v, err)
	}
	if v, err := s.Index(3); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	if _, err := s.Index(3); err == nil {
		t.Fatal("missing entropy")
	}
	var live Sources
	if v, err := live.Index(17); err != nil || v < 0 || v >= 17 {
		t.Fatal(v, err)
	}
}
