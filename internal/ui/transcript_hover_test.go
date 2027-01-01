package ui

import (
	"math"
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

func TestMessagesScrollHoverDoesNotPaintBackground(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	env.ctrl.HistSig.Set([]session.HistoryItem{
		{ID: "u1", Type: "message", OnPath: true, Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("hello")}}},
	})
	env.tester.Pump()
	ms := env.tester.FindKey("messages-scroll")
	if ms == nil {
		t.Fatal("messages-scroll missing")
	}
	b := ms.Bounds()
	env.tester.Move(b.X+b.W/2, b.Y+b.H/2)
	env.tester.Pump()
	for _, op := range env.tester.Scene().Ops {
		if op.Kind != kui.OpRect {
			continue
		}
		if math.Abs(op.Rect.W-b.W) < 1 && math.Abs(op.Rect.H-b.H) < 1 &&
			math.Abs(op.Rect.X-b.X) < 1 && math.Abs(op.Rect.Y-b.Y) < 1 && op.Color.A > 0 {
			t.Fatalf("messages-scroll painted a hover/background rect over the transcript: %+v", op)
		}
	}
}
