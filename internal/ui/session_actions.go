package ui

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	kui "github.com/amuluze/kite/ui"
)

// ToggleCardExpand toggles expanded output/diff view for a tool card key.
func (c *SessionController) ToggleCardExpand(key string) {
	m := map[string]bool{}
	for k, v := range c.ExpandedCardsSig.Peek() {
		m[k] = v
	}
	m[key] = !m[key]
	c.ExpandedCardsSig.Set(m)
}

// StagedDraft returns (creating on first access on UI thread) the inline edit buffer
// signal for a staged item's InputID.
// StagedDraft returns the inline edit buffer signal for a staged item's InputID.
func (c *SessionController) StagedDraft(id message.InputID, fallback string) *kui.Signal[string] {
	if s, ok := c.stagedDrafts[id]; ok {
		return s
	}
	s := kui.NewSignal(fallback)
	c.stagedDrafts[id] = s
	return s
}

// UnknownTargetEntry finds the EntryID of the message/tool result carrying Result.For == callID
// with status unknown, falling back to the latest unknown result on path.
func (c *SessionController) UnknownTargetEntry(callID string) message.EntryID {
	items := c.HistSig.Peek()
	var fallback message.EntryID
	for _, h := range items {
		if h.Message == nil {
			continue
		}
		for _, p := range h.Message.Parts {
			if r, ok := p.(message.Result); ok && r.Status == message.ResultUnknown {
				fallback = h.ID
				if callID != "" && string(r.For) == callID {
					return h.ID
				}
			}
		}
	}
	return fallback
}

// UnknownCount returns number of currently unknown tool results visible on path.
func (c *SessionController) UnknownCount() int {
	n := 0
	for _, r := range c.ToolOutSig.Peek() {
		if r.Status == message.ResultUnknown {
			n++
		}
	}
	return n
}

// AttachImages saves local image files via Session.PutAttachment on a worker.
// Failed saves never attach a reference (K50); references only appear in PendingFilesSig.
func (c *SessionController) AttachImages(paths []string) {
	if len(paths) == 0 {
		return
	}
	go c.attachImagesWorker(paths)
}

func (c *SessionController) attachImagesWorker(paths []string) {
	type item struct {
		blob message.Blob
		err  error
	}
	var added []message.Blob
	var errs []string
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			errs = append(errs, safeErrText(err))
			continue
		}
		mt := "image/png"
		lower := strings.ToLower(p)
		if strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") {
			mt = "image/jpeg"
		} else if strings.HasSuffix(lower, ".webp") {
			mt = "image/webp"
		} else if strings.HasSuffix(lower, ".gif") {
			mt = "image/gif"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		b, err := c.sess.PutAttachment(ctx, mt, f)
		cancel()
		_ = f.Close()
		if err != nil {
			errs = append(errs, safeErrText(err))
			continue
		}
		added = append(added, b)
	}
	c.postUI(func() {
		if len(added) > 0 {
			next := append([]message.Blob{}, c.PendingFilesSig.Peek()...)
			next = append(next, added...)
			c.PendingFilesSig.Set(next)
			c.NoticeSig.Set("图片已存入本地，发送时随请求上传")
		}
		if len(errs) > 0 {
			c.ActionErrSig.Set("图片保存失败，未附加引用：" + strings.Join(errs, "；"))
		}
	})
}
