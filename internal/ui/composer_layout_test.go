package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestLongTranscriptKeepsComposerInsideViewport(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()

	entries := make([]session.HistoryItem, 0, 40)
	for i := range 40 {
		entries = append(entries, session.HistoryItem{
			ID:     message.EntryID(fmt.Sprintf("layout-e-%02d", i)),
			Type:   "message",
			OnPath: true,
			Message: &message.Message{Role: "assistant", Parts: []message.Part{
				message.Text(fmt.Sprintf("段落 %d：第一行内容用于撑开消息高度。\n第二行内容。\n第三行内容。", i)),
			}},
		})
	}
	env.ctrl.HistSig.Set(entries)

	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	blob, err := env.sess.PutAttachment(ctx, "image/png", bytes.NewReader(pngBytes))
	cancel()
	if err != nil {
		t.Fatal(err)
	}

	env.ctrl.AttachmentsSig.Set([]PendingAttachment{{Key: "att-x", Name: "long-image-name.png", Status: AttachmentSaved, Blob: blob}})
	env.ctrl.NoticeSig.Set("图片已存入本地，发送时随请求上传")
	env.tester.Pump()

	card := env.tester.FindKey("composer-card")
	msgs := env.tester.FindKey("messages-scroll")
	if card == nil || msgs == nil {
		t.Fatalf("missing composer-card (%v) or messages-scroll (%v)", card, msgs)
	}
	cb := card.Bounds()
	mb := msgs.Bounds()
	t.Logf("composer bounds=%+v messages bounds=%+v session-view=%+v", cb, mb, env.tester.FindKey("session-view").Bounds())
	bottomLimit := 780.0
	if env.app.ShowStatusBarSig.Peek() {
		bottomLimit = 756
	}
	if cb.H < 80 || cb.Y+cb.H > bottomLimit {
		t.Fatalf("composer card squeezed or pushed under status bar: %+v (bottom=%.1f, want >=80pt high and <=%.0f)", cb, cb.Y+cb.H, bottomLimit)
	}
	if mb.H < 100 || mb.Y+mb.H > cb.Y+1 {
		t.Fatalf("message scroll overlaps or is squeezed: msgs=%+v composer=%+v", mb, cb)
	}
}
