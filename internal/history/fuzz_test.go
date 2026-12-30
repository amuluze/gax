package history

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/amu/gax/sdk/message"
)

func FuzzJSONLDecode(f *testing.F) {
	h := Header{}
	_ = h
	seedEntry := Entry{ID: "e1", Type: "message", Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("hello")}}}
	line, _ := EncodeEntry(seedEntry)
	f.Add([]byte("# header\n" + string(line) + "\n"))
	f.Add([]byte{})
	f.Add([]byte("{\"id\":\"x\",\"type\":\"note\"}\n{\"broken\":"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, entries, _, err := DecodeLines(bytes.NewReader(data))
		if err != nil {
			return
		}
		for _, e := range entries {
			b, encErr := EncodeEntry(e)
			if encErr != nil {
				t.Fatalf("re-encode decoded entry failed: %v", encErr)
			}
			_, dec2, _, err2 := DecodeLines(bytes.NewReader(append(b, '\n')))
			if err2 != nil || len(dec2) != 1 {
				t.Fatalf("re-decode of single encoded entry failed: err=%v", err2)
			}
		}
	})
}

func fuzzGraphFromBytes(data []byte) ([]Entry, message.EntryID) {
	n := 1 + int(data[0]%24)
	idx := 1
	nextByte := func() byte {
		if idx < len(data) {
			b := data[idx]
			idx++
			return b
		}
		return byte(idx * 37)
	}
	entries := make([]Entry, 0, n)
	for i := 0; i < n; i++ {
		id := message.EntryID(fmt.Sprintf("e%d", i))
		parent := message.EntryID("")
		if i > 0 {
			p := int(nextByte()) % i
			parent = entries[p].ID
		}
		adv := nextByte()%3 != 0
		typ := "message"
		var m *message.Message
		if i == 0 {
			typ = "message"
			m = &message.Message{Role: "user", Parts: []message.Part{message.Text("root task")}}
		} else {
			switch nextByte() % 5 {
			case 0:
				typ = "note"
				m = nil
			case 1:
				m = &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: message.CallID(fmt.Sprintf("c%d", i)), Name: "bash", Arguments: `{"command":"true"}`}}}
			case 2:
				m = &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: message.CallID(fmt.Sprintf("c%d", max(1, i-1))), Status: message.ResultOK, Text: "ok"}}}
			default:
				role := "assistant"
				if nextByte()%2 == 0 {
					role = "user"
				}
				m = &message.Message{Role: role, Parts: []message.Part{message.Text(fmt.Sprintf("step %d", i))}}
			}
		}
		entries = append(entries, Entry{ID: id, ParentID: parent, Type: typ, Advance: adv, Message: m, Summary: fmt.Sprintf("s%d", i), Source: "job_result", ModelVisible: false})
	}
	leaf := entries[int(nextByte())%len(entries)].ID
	return entries, leaf
}

func FuzzResolveCutTargets(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{0, 255, 17, 33, 64, 99, 128, 2, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		entries, leaf := fuzzGraphFromBytes(data)
		g, err := Build(entries)
		if err != nil {
			return // malformed fuzz tree rejected cleanly
		}
		for _, kind := range []CutKind{NavigateTarget, BranchTarget, ForkTarget} {
			// Pick an entry ID deterministically from data.
			id := entries[int(data[0])%len(entries)].ID
			r1, _, err1 := ResolveCut(g, leaf, id, kind)
			r2, _, err2 := ResolveCut(g, leaf, id, kind)
			if (err1 == nil) != (err2 == nil) || r1 != r2 {
				t.Fatal("ResolveCut not deterministic")
			}
		}
	})
}

func FuzzProjectMessagesAndRange(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		entries, leaf := fuzzGraphFromBytes(data)
		g, err := Build(entries)
		if err != nil {
			return
		}
		msgs, err := ProjectMessages(entries, leaf)
		if err != nil {
			return
		}
		// Model projection must never carry Opaque parts.
		for _, m := range msgs {
			for _, p := range m.Parts {
				if _, ok := p.(message.Opaque); ok {
					t.Fatal("ProjectMessages leaked Opaque part into model projection")
				}
			}
		}
		a := entries[int(data[0])%len(entries)].ID
		b := entries[int(data[len(data)-1])%len(entries)].ID
		_ = g
		_, _ = ProjectRange(entries, a, b)
	})
}
