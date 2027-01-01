package coding

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func fragmentEvent(seq uint64, text string) session.Event {
	return session.Event{
		Stamp: session.Stamp{At: session.Cursor{Instance: "instance", Seq: seq}, View: session.ViewID{Instance: "instance"}},
		Kind:  session.EventMessage, Payload: session.MessageEvent{Entry: "entry", Fragment: text},
	}
}

func subscribeEvents(t *testing.T, l *eventLog, after uint64) session.Subscription {
	t.Helper()
	s, err := l.subscribe(after)
	if err != nil {
		t.Fatalf("subscribe after %d: %v", after, err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func readEvent(t *testing.T, s session.Subscription, seq uint64) session.Event {
	t.Helper()
	e, err := s.Next(t.Context())
	if err != nil || e.Stamp.At.Seq != seq {
		t.Fatalf("Next: seq %d, err %v; want seq %d", e.Stamp.At.Seq, err, seq)
	}
	return e
}

func TestEventLogReplayAndLiveK05(t *testing.T) {
	var l eventLog
	for seq := uint64(1); seq <= 1025; seq++ {
		l.publish(fragmentEvent(seq, "text"))
	}
	if _, err := l.subscribe(0); !errors.Is(err, session.ErrGap) {
		t.Fatalf("evicted cursor: %v", err)
	}
	s := subscribeEvents(t, &l, 1)
	readEvent(t, s, 2)
	l.publish(fragmentEvent(1026, "live"))
	for seq := uint64(3); seq <= 1026; seq++ {
		readEvent(t, s, seq)
	}
}

func TestEventLogSlowSubscriber(t *testing.T) {
	for _, tc := range []struct {
		name  string
		text  string
		limit uint64
	}{
		{"count", "x", 256},
		{"bytes", strings.Repeat("\n", 120<<10), 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var l eventLog
			slow := subscribeEvents(t, &l, 0)
			fast := subscribeEvents(t, &l, 0)
			atLimit := subscribeEvents(t, &l, 0)
			for seq := uint64(1); seq <= tc.limit+1; seq++ {
				l.publish(fragmentEvent(seq, tc.text))
				readEvent(t, fast, seq)
				if seq == tc.limit {
					readEvent(t, atLimit, 1)
				}
			}
			readEvent(t, atLimit, 2)
			if _, err := slow.Next(t.Context()); !errors.Is(err, session.ErrGap) {
				t.Fatalf("slow subscriber: %v", err)
			}
		})
	}
}

func TestEventLogSizeAndReferenceK05(t *testing.T) {
	var l eventLog
	base, err := json.Marshal(fragmentEvent(1, ""))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", (256<<10)-len(base))
	s := subscribeEvents(t, &l, 0)
	l.publish(fragmentEvent(1, text))
	if readEvent(t, s, 1).Kind != session.EventMessage {
		t.Fatal("replaced at size limit")
	}
	e := fragmentEvent(2, text+"x")
	l.publish(e)
	got := readEvent(t, s, 2)
	if got.Stamp != e.Stamp || got.Kind != session.EventReference || got.Payload != (session.ReferenceEvent{Original: session.EventMessage, Entry: "entry"}) {
		t.Fatalf("unexpected replacement: %v %v", got.Stamp, got.Kind)
	}
	for seq := uint64(3); seq <= 19; seq++ {
		l.publish(fragmentEvent(seq, text[:240<<10]))
	}
	if _, err := l.subscribe(0); !errors.Is(err, session.ErrGap) {
		t.Fatalf("expected eviction by bytes, got %v", err)
	}
	readEvent(t, subscribeEvents(t, &l, 1), 2)
}

func TestEventLogFrozenPayloads(t *testing.T) {
	var l eventLog
	s := subscribeEvents(t, &l, 0)
	m := message.Message{Parts: []message.Part{message.Opaque{Data: []byte("secret")}, message.Text("hello")}}
	result := session.RunResult{ID: "run", Outcome: session.RunCompleted}
	l.publish(session.Event{Stamp: session.Stamp{At: session.Cursor{Seq: 1}}, Kind: session.EventMessage, Payload: session.MessageEvent{Final: &m}})
	l.publish(session.Event{Stamp: session.Stamp{At: session.Cursor{Seq: 2}}, Kind: session.EventRun, Payload: session.RunEvent{Result: &result}})
	if len(m.Parts) != 2 {
		t.Fatal("publish changed original message")
	}
	m.Parts[1] = message.Text("changed")
	result.ID = "changed"
	for _, sub := range []session.Subscription{s, subscribeEvents(t, &l, 0)} {
		final := readEvent(t, sub, 1).Payload.(session.MessageEvent).Final
		if len(final.Parts) != 1 || final.Parts[0] != message.Text("hello") {
			t.Fatal("leaked private or mutable data")
		}
		final.Parts[0] = message.Text("edited")
		r := readEvent(t, sub, 2).Payload.(session.RunEvent).Result
		if r.ID != "run" {
			t.Fatalf("mutated result: %v", r)
		}
		r.ID = "edited"
	}
}

func TestEventLogWakeups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l eventLog
		a, b := subscribeEvents(t, &l, 0), subscribeEvents(t, &l, 0)
		wait := func(ctx context.Context, s session.Subscription) <-chan error {
			ch := make(chan error, 1)
			go func() { _, err := s.Next(ctx); ch <- err }()
			synctest.Wait()
			return ch
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := wait(ctx, a)
		cancel()
		if err := <-canceled; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Next: %v", err)
		}
		first, second := wait(t.Context(), a), wait(t.Context(), b)
		a.Close()
		if err := <-first; !errors.Is(err, session.ErrClosed) {
			t.Fatalf("subscription Close: %v", err)
		}
		l.publish(fragmentEvent(1, "live"))
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		last := wait(t.Context(), b)
		l.close()
		if err := <-last; !errors.Is(err, session.ErrClosed) {
			t.Fatalf("log close: %v", err)
		}
	})
}
