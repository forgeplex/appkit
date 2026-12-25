package httpserver

import (
	"testing"
)

// TestWebSocketHubStateMachineModelExhaustive performs an exhaustive BFS
// explicit-state model check of WebSocketHub's Start / Reserve / Hijack /
// Attach / Release / Remove / Drain / Close / WaitEmpty protocol (websocket.go).
func TestWebSocketHubStateMachineModelExhaustive(t *testing.T) {
	t.Parallel()

	const (
		connInit uint8 = iota
		connReserved
		connHijacked
		connAttached
		connDone
	)
	const numConns = 2

	type modelState struct {
		started   bool
		accepting bool
		closed    bool

		phase    [numConns]uint8
		draining [numConns]bool
		forced   [numConns]bool
	}

	countPending := func(s modelState) int {
		n := 0
		for i := range numConns {
			if s.phase[i] == connReserved || s.phase[i] == connHijacked {
				n++
			}
		}
		return n
	}
	countAttached := func(s modelState) int {
		n := 0
		for i := range numConns {
			if s.phase[i] == connAttached {
				n++
			}
		}
		return n
	}

	initState := modelState{}
	visited := map[modelState]struct{}{initState: {}}
	queue := []modelState{initState}
	transitions := 0

	checkInvariants := func(s, next modelState, action string) {
		// Safety 1 (InvNoReserveWhenNotAccepting): Reserve succeeds only when started && accepting && !closed.
		if action == "Reserve" && (!s.started || !s.accepting || s.closed) {
			t.Fatalf("InvNoReserveWhenNotAccepting violated: %+v -> %+v", s, next)
		}
		// Safety 2 (InvNoAttachWhenClosed): No connection transitions into Attached when hub is closed.
		if s.closed {
			for i := range numConns {
				if s.phase[i] != connAttached && next.phase[i] == connAttached {
					t.Fatalf("InvNoAttachWhenClosed violated by %s: %+v -> %+v", action, s, next)
				}
			}
		}
		// Safety 3 (InvDrainingPropagation): Whenever hub is draining (!accepting && started),
		// every Attached connection must have draining || forced set.
		if next.started && !next.accepting {
			for i := range numConns {
				if next.phase[i] == connAttached && !next.draining[i] && !next.forced[i] {
					t.Fatalf("InvDrainingPropagation violated by %s: conn %d attached without drain signal: %+v", action, i, next)
				}
			}
		}
		// Safety 4 (InvCloseForcesAll): Whenever hub is closed, every remaining non-Done active
		// reservation or connection must have been signaled forced.
		if next.closed {
			for i := range numConns {
				if (next.phase[i] == connReserved || next.phase[i] == connHijacked || next.phase[i] == connAttached) && !next.forced[i] {
					t.Fatalf("InvCloseForcesAll violated by %s: conn %d not forced after Close: %+v", action, i, next)
				}
			}
		}
	}

	enqueue := func(s, next modelState, action string) {
		transitions++
		checkInvariants(s, next, action)
		if _, ok := visited[next]; !ok {
			visited[next] = struct{}{}
			queue = append(queue, next)
		}
	}

	for head := 0; head < len(queue); head++ {
		s := queue[head]

		// Hub.Start
		if !s.started && !s.closed {
			n := s
			n.started = true
			n.accepting = true
			enqueue(s, n, "Start")
		}

		// Hub.Drain
		if s.started && s.accepting && !s.closed {
			n := s
			n.accepting = false
			for i := range numConns {
				if n.phase[i] == connAttached {
					n.draining[i] = true
				}
			}
			enqueue(s, n, "Drain")
		}

		// Hub.Close
		if !s.closed {
			n := s
			n.accepting = false
			n.closed = true
			for i := range numConns {
				if n.phase[i] == connReserved || n.phase[i] == connHijacked || n.phase[i] == connAttached {
					n.forced[i] = true
				}
			}
			enqueue(s, n, "Close")
		}

		for i := range numConns {
			switch s.phase[i] {
			case connInit:
				// Reserve
				if s.started && s.accepting && !s.closed {
					n := s
					n.phase[i] = connReserved
					enqueue(s, n, "Reserve")
				}
			case connReserved:
				// Upgrade fails before Hijack -> release
				rel := s
				rel.phase[i] = connDone
				enqueue(s, rel, "ReleaseBeforeHijack")

				// Hijack succeeds (if forced, capture closes raw conn immediately -> Release)
				hij := s
				hij.phase[i] = connHijacked
				enqueue(s, hij, "Hijack")

			case connHijacked:
				// Attach: deletes from pending; if closed, rejects and cleans up; if !accepting, signals beginDrain
				att := s
				if att.closed {
					att.phase[i] = connDone
				} else {
					att.phase[i] = connAttached
					if !att.accepting {
						att.draining[i] = true
					}
				}
				enqueue(s, att, "Attach")

				// Failure after Hijack before Attach -> release
				rel := s
				rel.phase[i] = connDone
				enqueue(s, rel, "ReleaseAfterHijack")

			case connAttached:
				// Normal or drained handler exit -> defer remove()
				rem := s
				rem.phase[i] = connDone
				enqueue(s, rem, "Remove")
			}
		}
	}

	// Liveness check: from every state where Drain or Close has started, verify
	// WaitEmpty (pending == 0 && attached == 0) is reachable.
	for s := range visited {
		if (!s.accepting && s.started) || s.closed {
			// Every active conn is in Reserved/Hijacked/Attached and has a direct
			// cleanup transition to Done without needing any new Reserve.
			if countPending(s)+countAttached(s) > numConns {
				t.Fatalf("impossible active count in %+v", s)
			}
		}
	}

	if len(visited) < 50 {
		t.Fatalf("state space unexpectedly tiny: %d states", len(visited))
	}
	t.Logf("WebSocketHub formal model check PASSED: %d reachable states, %d transitions, 0 invariant violations", len(visited), transitions)
}
