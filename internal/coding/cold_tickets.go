package coding

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/amu/gax/sdk/session"
)

// inputHash is the content identity of an input: sha256 over its canonical
// JSON. Equal hashes mean the very same input.
func inputHash(in session.Input) [32]byte {
	b, _ := json.Marshal(in)
	return sha256.Sum256(b)
}

// evictTicketsLocked moves completed, terminal tickets out of the hot map into
// the exact cold index when hot capacity is reached. Caller holds s.gate.
// An identity leaves s.tickets in the same critical section that files it in
// the index, so eviction can never make an accepted PromptID execute again;
// once the index is full nothing is evicted and the caller rejects new IDs.
func (s *Session) evictTicketsLocked() {
	if len(s.tickets) < maxPromptTickets {
		return
	}
	for id, t := range s.tickets {
		if len(s.tickets) < maxPromptTickets {
			return
		}
		if !t.evictable.Load() {
			continue
		}
		select {
		case <-t.ready:
		default:
			continue
		}
		if s.cold.full() {
			return
		}
		// evictable is only stored AFTER the last write to t.current (atomic happens-before).
		h := inputHash(t.input)
		s.cold.put(id, coldRecord{ID: id, Hash: h[:], Receipt: t.current})
		delete(s.tickets, id)
	}
}
