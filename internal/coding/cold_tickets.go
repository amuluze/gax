package coding

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// maxColdTickets bounds exact cold receipt records kept in memory per session.
// Once the cold budget is full and hot slots cannot be freed, new PromptIDs are
// rejected with queue_full (fail-closed): an old PromptID is NEVER forgotten or
// re-executed because of eviction.
const maxColdTickets = 65536

type coldReceipt struct {
	input   session.Input
	hash    [32]byte
	receipt session.Receipt
}

func inputHash(in session.Input) [32]byte {
	b, _ := json.Marshal(in)
	return sha256.Sum256(b)
}

// evictTicketsLocked moves completed, terminal tickets out of the hot map into
// the exact cold index when hot capacity is reached. Caller holds s.gate.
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
		if s.coldReceipts == nil {
			s.coldReceipts = make(map[message.PromptID]coldReceipt)
		}
		if len(s.coldReceipts) >= maxColdTickets {
			return
		}
		// evictable is only stored AFTER the last write to t.current (atomic happens-before).
		s.coldReceipts[id] = coldReceipt{input: t.input, hash: inputHash(t.input), receipt: t.current}
		delete(s.tickets, id)
	}
}
