// Package runtimeinput provides per-service time, IDs and entropy.
package runtimeinput

import (
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"time"
)

// Sources defaults to UTC wall time and cryptographic randomness.
// Configure fixtures before sharing a service. Production callers use the zero value.
type Sources struct {
	clock  func() time.Time
	random io.Reader
}

// Fixture returns isolated sources for deterministic tests. The caller owns
// synchronization of any shared clock and reader.
func Fixture(clock func() time.Time, random io.Reader) Sources {
	if clock == nil || random == nil {
		panic("runtimeinput: incomplete fixture")
	}
	return Sources{clock, random}
}

func (s Sources) Now() time.Time {
	if s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

// Random fills dst or clears it on failure. Never fall back to weaker entropy.
func (s Sources) Random(dst []byte) error {
	if s.random == nil {
		_, err := rand.Read(dst)
		return err
	}
	_, err := io.ReadFull(s.random, dst)
	if err != nil {
		clear(dst)
	}
	return err
}

// ID returns a canonical UUIDv4.
func (s Sources) ID() (string, error) {
	var b [16]byte
	if err := s.Random(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// Index chooses uniformly in [0,n) without modulo bias. Entropy failures
// are returned to the caller, including when a fixture runs out of bytes.
func (s Sources) Index(n int) (int, error) {
	if n <= 0 {
		return 0, fmt.Errorf("runtimeinput: expected positive bound, got %d", n)
	}
	r := s.random
	if r == nil {
		r = rand.Reader
	}
	v, err := rand.Int(r, big.NewInt(int64(n)))
	if err != nil {
		return 0, err
	}
	return int(v.Int64()), nil
}
