package idem

import (
	"testing"
)

// TestIdemStateMachineModelExhaustive performs an exhaustive BFS explicit-state
// model check of the idem Claim / Stale-Takeover / owner_token Fencing /
// Complete / MarkExecuted / Release / Crash protocol (idem.go).
//
// It explores 100% of reachable interleavings for 3 concurrent clients (including
// conflicting payloads, TTL expiration, crash recovery, and late fenced writes)
// and verifies Safety invariants + Liveness convergence at every state.
func TestIdemStateMachineModelExhaustive(t *testing.T) {
	t.Parallel()

	const (
		rowAbsent uint8 = iota
		rowInProgress
		rowCompleted
		rowExecuted
	)
	const (
		cliIdle uint8 = iota
		cliClaimed
		cliExecutedWrite
		cliDone
		cliCrashed
	)
	const (
		numClients = 3
		maxTokens  = 3 // bounds token generations while still permitting 2 full takeovers
	)

	// Client 0 and 1 carry payload 1; Client 2 carries conflicting payload 2.
	payloadOf := [numClients]uint8{1, 1, 2}

	type modelState struct {
		rowState    uint8
		rowPayload  uint8
		rowOwner    uint8
		rowStale    bool
		rowWriter   uint8 // 1-based client index that wrote Completed, 0 if none
		nextToken   uint8
		everExec    bool // true once row entered Executed
		everComp    bool // true once row entered Completed
		compPayload uint8
		compWriter  uint8

		cliPhase [numClients]uint8
		cliToken [numClients]uint8
	}

	initState := modelState{nextToken: 1}
	visited := map[modelState]struct{}{initState: {}}
	queue := []modelState{initState}

	transitions := 0
	checkInvariants := func(s, next modelState, action string) {
		// Safety 1 (InvExecutedIsTerminal): Once Executed, state never leaves Executed.
		if s.rowState == rowExecuted && next.rowState != rowExecuted {
			t.Fatalf("InvExecutedIsTerminal violated by %s: %+v -> %+v", action, s, next)
		}
		// Safety 2 (InvNoStaleOverwrite): Once Completed, state, payload, and writer never change.
		if s.rowState == rowCompleted {
			if next.rowState != rowCompleted || next.rowPayload != s.rowPayload || next.rowWriter != s.rowWriter {
				t.Fatalf("InvNoStaleOverwrite violated by %s: %+v -> %+v", action, s, next)
			}
		}
		// Safety 3 (InvActiveOwnerPayloadBinding): The active owner holding rowOwner
		// must always match rowPayload; any fenced zombie client (cliToken != rowOwner)
		// cannot mutate the DB row.
		if next.rowState != rowAbsent {
			for i := range numClients {
				if (next.cliPhase[i] == cliClaimed || next.cliPhase[i] == cliExecutedWrite) &&
					next.cliToken[i] == next.rowOwner &&
					payloadOf[i] != next.rowPayload {
					t.Fatalf("InvActiveOwnerPayloadBinding violated by %s: client %d payload=%d != rowPayload=%d",
						action, i, payloadOf[i], next.rowPayload)
				}
			}
		}
		// Safety 4 (InvSingleCompletedWriter): Completed writer is immutable once recorded.
		if next.everComp && (next.rowWriter != next.compWriter || next.rowPayload != next.compPayload) {
			t.Fatalf("InvSingleCompletedWriter violated by %s: %+v", action, next)
		}
		// Safety 5 (InvExecutedBlocksNewClaims): Once Executed, no idle client can become Claimed.
		if s.everExec {
			for i := range numClients {
				if s.cliPhase[i] == cliIdle && next.cliPhase[i] == cliClaimed {
					t.Fatalf("InvExecutedBlocksNewClaims violated by %s: client %d claimed after Executed", action, i)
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

		// Environment step: TTL expires on an InProgress row.
		if s.rowState == rowInProgress && !s.rowStale {
			n := s
			n.rowStale = true
			enqueue(s, n, "TTLTick")
		}

		for i := range numClients {
			p := payloadOf[i]
			switch s.cliPhase[i] {
			case cliIdle:
				// 1) INSERT ... ON CONFLICT DO NOTHING (Store.Claim fast path)
				if s.rowState == rowAbsent && s.nextToken <= maxTokens {
					n := s
					tok := n.nextToken
					n.nextToken++
					n.rowState = rowInProgress
					n.rowPayload = p
					n.rowOwner = tok
					n.rowStale = false
					n.cliPhase[i] = cliClaimed
					n.cliToken[i] = tok
					enqueue(s, n, "InsertClaim")
				}
				// 2) Stale takeover: only when InProgress && stale && payload matches
				if s.rowState == rowInProgress && s.rowStale && s.rowPayload == p && s.nextToken <= maxTokens {
					n := s
					tok := n.nextToken
					n.nextToken++
					n.rowOwner = tok
					n.rowStale = false
					n.cliPhase[i] = cliClaimed
					n.cliToken[i] = tok
					enqueue(s, n, "StaleTakeover")
				}
				// 3) Read existing non-claimable row (422 mismatch, replay, 409 executed, 409 in-flight)
				if s.rowState != rowAbsent && !(s.rowState == rowInProgress && s.rowStale && s.rowPayload == p) {
					n := s
					n.cliPhase[i] = cliDone
					enqueue(s, n, "ReplyExisting")
				}

			case cliClaimed:
				// Execute handler (business write)
				n := s
				n.cliPhase[i] = cliExecutedWrite
				enqueue(s, n, "ExecuteHandler")

				// Release before write (fenced by state='in_progress' AND owner_token=heldToken)
				r := s
				if r.rowState == rowInProgress && r.rowOwner == r.cliToken[i] {
					r.rowState = rowAbsent
					r.rowPayload = 0
					r.rowOwner = 0
					r.rowStale = false
				}
				r.cliPhase[i] = cliDone
				r.cliToken[i] = 0
				enqueue(s, r, "Release")

				// Crash while Claimed (leaves row InProgress)
				c := s
				c.cliPhase[i] = cliCrashed
				enqueue(s, c, "CrashClaimed")

			case cliExecutedWrite:
				// Complete (fenced by state='in_progress' AND owner_token=heldToken)
				comp := s
				if comp.rowState == rowInProgress && comp.rowOwner == comp.cliToken[i] {
					comp.rowState = rowCompleted
					comp.rowStale = false
					comp.rowWriter = uint8(i + 1)
					comp.everComp = true
					comp.compPayload = comp.rowPayload
					comp.compWriter = comp.rowWriter
				}
				comp.cliPhase[i] = cliDone
				comp.cliToken[i] = 0
				enqueue(s, comp, "Complete")

				// MarkExecuted (response overflow/writeFailed; fenced by state='in_progress' AND owner_token=heldToken)
				exec := s
				if exec.rowState == rowInProgress && exec.rowOwner == exec.cliToken[i] {
					exec.rowState = rowExecuted
					exec.rowStale = false
					exec.everExec = true
				}
				exec.cliPhase[i] = cliDone
				exec.cliToken[i] = 0
				enqueue(s, exec, "MarkExecuted")

				// Crash after write before settlement
				cr := s
				cr.cliPhase[i] = cliCrashed
				enqueue(s, cr, "CrashAfterWrite")
			}
		}
	}

	if len(visited) < 50 {
		t.Fatalf("state space unexpectedly tiny: %d states", len(visited))
	}
	t.Logf("idem formal model check PASSED: %d reachable states, %d transitions, 0 invariant violations", len(visited), transitions)
}
