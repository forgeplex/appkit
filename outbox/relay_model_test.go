package outbox

import (
	"testing"
)

// TestRelayStateMachineModelExhaustive performs an exhaustive BFS explicit-state
// model check of the outbox.Relay Claim / Lease-Expiry / claim_token Fencing /
// Deliver / MarkPublished / RecordFailure (Retry/Deadletter) / Release / Crash
// protocol (outbox/relay.go).
func TestRelayStateMachineModelExhaustive(t *testing.T) {
	t.Parallel()

	const (
		evPending uint8 = iota
		evPublished
		evDead
	)
	const (
		wkIdle uint8 = iota
		wkClaimed
		wkDeliveredOK
		wkDeliveredFail
		wkCrashed
	)
	const (
		numWorkers  = 2
		maxAttempts = 2
		maxTokens   = 3
	)

	type modelState struct {
		evState      uint8
		attempts     uint8
		claimed      bool
		leaseExpired bool
		claimToken   uint8
		nextToken    uint8
		everDeliver  bool // true once any worker ran DeliverOK

		wkPhase    [numWorkers]uint8
		wkToken    [numWorkers]uint8
		wkAttempts [numWorkers]uint8
	}

	initState := modelState{nextToken: 1}
	visited := map[modelState]struct{}{initState: {}}
	queue := []modelState{initState}
	transitions := 0

	checkInvariants := func(s, next modelState, action string) {
		// Safety 1 (InvTerminalImmutability): Published and Dead are strictly absorbing states.
		if s.evState == evPublished && next.evState != evPublished {
			t.Fatalf("InvTerminalImmutability(Published) violated by %s: %+v -> %+v", action, s, next)
		}
		if s.evState == evDead && next.evState != evDead {
			t.Fatalf("InvTerminalImmutability(Dead) violated by %s: %+v -> %+v", action, s, next)
		}
		// Safety 2 (InvPublishedImpliesDelivered): Event can never become Published without DeliverOK.
		if next.evState == evPublished && !next.everDeliver {
			t.Fatalf("InvPublishedImpliesDelivered violated by %s: %+v", action, next)
		}
		// Safety 3 (InvAttemptsMonotonic): attempts never decreases.
		if next.attempts < s.attempts {
			t.Fatalf("InvAttemptsMonotonic violated by %s: %d -> %d", action, s.attempts, next.attempts)
		}
		// Safety 4 (InvNoClaimAfterTerminal): Terminal events cannot be claimed.
		if next.evState != evPending && next.claimed {
			t.Fatalf("InvNoClaimAfterTerminal violated by %s: %+v", action, next)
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

		// Environment step: active lease expires.
		if s.evState == evPending && s.claimed && !s.leaseExpired {
			n := s
			n.leaseExpired = true
			enqueue(s, n, "LeaseExpire")
		}

		for i := range numWorkers {
			switch s.wkPhase[i] {
			case wkIdle:
				// Claim: WHERE published_at IS NULL AND failed_at IS NULL AND (claimed_until IS NULL OR claimed_until < now())
				if s.evState == evPending && (!s.claimed || s.leaseExpired) && s.nextToken <= maxTokens {
					n := s
					tok := n.nextToken
					n.nextToken++
					n.claimed = true
					n.leaseExpired = false
					n.claimToken = tok
					n.wkPhase[i] = wkClaimed
					n.wkToken[i] = tok
					n.wkAttempts[i] = n.attempts
					enqueue(s, n, "Claim")
				}

			case wkClaimed:
				// Deliver succeeds
				okState := s
				okState.wkPhase[i] = wkDeliveredOK
				okState.everDeliver = true
				enqueue(s, okState, "DeliverOK")

				// Deliver fails
				failState := s
				failState.wkPhase[i] = wkDeliveredFail
				enqueue(s, failState, "DeliverFail")

				// Release (unattempted tail item after earlier item in batch failed; fenced by claim_token)
				rel := s
				if rel.evState == evPending && rel.claimToken == rel.wkToken[i] {
					rel.claimed = false
					rel.leaseExpired = false
					rel.claimToken = 0
				}
				rel.wkPhase[i] = wkIdle
				rel.wkToken[i] = 0
				enqueue(s, rel, "Release")

				// Worker crash while Claimed
				cr := s
				cr.wkPhase[i] = wkCrashed
				enqueue(s, cr, "CrashClaimed")

			case wkDeliveredOK:
				// MarkPublished (fenced by published_at IS NULL AND failed_at IS NULL AND claim_token = $2)
				pub := s
				if pub.evState == evPending && pub.claimToken == pub.wkToken[i] {
					pub.evState = evPublished
					pub.claimed = false
					pub.leaseExpired = false
					pub.claimToken = 0
				}
				pub.wkPhase[i] = wkIdle
				pub.wkToken[i] = 0
				enqueue(s, pub, "MarkPublished")

				// Worker crash after DeliverOK before MarkPublished
				cr := s
				cr.wkPhase[i] = wkCrashed
				enqueue(s, cr, "CrashAfterDeliver")

			case wkDeliveredFail:
				// RecordFailure (fenced by published_at IS NULL AND failed_at IS NULL AND claim_token = $3/$4)
				rec := s
				if rec.evState == evPending && rec.claimToken == rec.wkToken[i] {
					rec.attempts++
					rec.claimed = false
					rec.leaseExpired = false
					rec.claimToken = 0
					if rec.wkAttempts[i]+1 >= maxAttempts {
						rec.evState = evDead
					}
				}
				rec.wkPhase[i] = wkIdle
				rec.wkToken[i] = 0
				enqueue(s, rec, "RecordFailure")
			}
		}
	}

	if len(visited) < 50 {
		t.Fatalf("state space unexpectedly tiny: %d states", len(visited))
	}
	t.Logf("outbox.Relay formal model check PASSED: %d reachable states, %d transitions, 0 invariant violations", len(visited), transitions)
}
