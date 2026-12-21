package appkit

import (
	"context"
	"testing"
)

// WithActor and ActorFrom must clone Actor.Perms in both directions so that
// in-place mutation of the caller's slice or of a returned actor cannot
// silently change the shared permission snapshot.
func TestActorPermsDefensiveCopy(t *testing.T) {
	perms := []string{"files:read", "files:write"}
	ctx := WithActor(context.Background(), Actor{UserID: "u-1", Perms: perms})
	// Mutating the caller's slice after the store must not leak into the ctx.
	perms[0] = "mutated"

	actor, ok := ActorFrom(ctx)
	if !ok {
		t.Fatal("expected authenticated actor")
	}
	if actor.Perms[0] != "files:read" {
		t.Fatalf("stored Perms were mutated by caller slice: %v", actor.Perms)
	}

	// Mutating the returned slice must not leak into the ctx either.
	actor.Perms[0] = "mutated-again"
	actor2, ok := ActorFrom(ctx)
	if !ok {
		t.Fatal("expected authenticated actor")
	}
	if actor2.Perms[0] != "files:read" {
		t.Fatalf("returned Perms were mutated by caller: %v", actor2.Perms)
	}
}
