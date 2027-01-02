package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	kui "github.com/amuluze/kite/ui"
	_ "golang.org/x/image/webp"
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
//
// The terminal EventTool names that entry (ToolEvent.ResultEntry) before the
// EventMessage carrying it reaches HistSig; the unknown-hold card is live
// during that gap, so the event's entry is consulted first and the history
// lookup is the fallback (and the only source after a history rebuild).
func (c *SessionController) UnknownTargetEntry(callID string) message.EntryID {
	if callID != "" {
		if id, ok := c.toolResultEntry[callID]; ok {
			if r, ok := c.toolOut[callID]; ok && r.Status == message.ResultUnknown {
				return id
			}
		}
	}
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

const (
	AttachmentSaving = "saving"
	AttachmentSaved  = "saved"
	AttachmentFailed = "failed"
)

// PendingAttachment is one composer attachment chip. Only Status==saved items
// carry a blob reference; saving/failed items never reach a submitted Input.
type PendingAttachment struct {
	Key    string
	Path   string
	Name   string
	Blob   message.Blob
	Status string
	Err    string
}

func attachmentMediaType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".png":
		return "image/png"
	default:
		return "application/octet-stream"
	}
}

// attachmentsBlockSubmitOnUI reports whether any attachment is still saving or
// failed: such a chip must resolve by retry/remove before the draft can send.
func (c *SessionController) attachmentsBlockSubmitOnUI() bool {
	for _, it := range c.AttachmentsSig.Peek() {
		if it.Status != AttachmentSaved {
			return true
		}
	}
	return false
}

func hasFailedAttachment(items []PendingAttachment) bool {
	for _, it := range items {
		if it.Status == AttachmentFailed {
			return true
		}
	}
	return false
}

func (c *SessionController) clearAttachmentFailureOnUI() {
	if strings.HasPrefix(c.ActionErrSig.Peek(), "图片保存失败") && !hasFailedAttachment(c.AttachmentsSig.Peek()) {
		c.ActionErrSig.Set("")
	}
}

// AttachImagesThenSubmit submits once every queued attachment is saved; a save
// failure clears the auto-submit flag so the user retries/removes it manually.
func (c *SessionController) AttachImagesThenSubmit(paths []string) {
	if len(paths) == 0 {
		c.SubmitDraft(false)
		return
	}
	c.submitAfterAttachments = true
	c.AttachImages(paths)
}

func (c *SessionController) maybeSubmitAfterAttachmentsOnUI() {
	if !c.submitAfterAttachments || c.attachmentsBlockSubmitOnUI() {
		return
	}
	c.submitAfterAttachments = false
	c.SubmitDraft(false)
}

// AttachImages registers composer chips synchronously on the UI thread, then
// saves each file via Session.PutAttachment on a worker. Removal while saving
// is final: the late receipt is discarded instead of resurrecting the chip.
func (c *SessionController) AttachImages(paths []string) {
	if len(paths) == 0 {
		return
	}
	items := append([]PendingAttachment{}, c.AttachmentsSig.Peek()...)
	type job struct{ key, path string }
	jobs := make([]job, 0, len(paths))
	for _, p := range paths {
		c.attachSeq++
		key := fmt.Sprintf("att-%d", c.attachSeq)
		items = append(items, PendingAttachment{
			Key:    key,
			Path:   p,
			Name:   filepath.Base(p),
			Status: AttachmentSaving,
		})
		jobs = append(jobs, job{key: key, path: p})
	}
	c.publishAttachmentsOnUI(items)
	for _, j := range jobs {
		go c.attachOneWorker(j.key, j.path)
	}
}

func (c *SessionController) attachOneWorker(key, path string) {
	f, err := os.Open(path)
	var blob message.Blob
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		blob, err = c.sess.PutAttachment(ctx, attachmentMediaType(path), f)
		cancel()
		_ = f.Close()
	}
	c.postUI(func() {
		if err != nil {
			c.failAttachmentOnUI(key, safeErrText(err))
			return
		}
		c.completeAttachmentOnUI(key, blob)
	})
}

func (c *SessionController) completeAttachmentOnUI(key string, blob message.Blob) {
	items := append([]PendingAttachment{}, c.AttachmentsSig.Peek()...)
	found := false
	tempPath := ""
	for i := range items {
		if items[i].Key == key {
			items[i].Blob = blob
			items[i].Status = AttachmentSaved
			items[i].Err = ""
			if isClipboardTempAttachment(items[i].Path) {
				tempPath = items[i].Path
			}
			found = true
			break
		}
	}
	if !found {
		return // removed while saving; late receipt must not re-add it
	}
	c.publishAttachmentsOnUI(items)
	cleanupClipboardTempAttachment(tempPath)
	c.clearAttachmentFailureOnUI()
	c.markLocalDraftChangedOnUI()
	c.NoticeSig.Set("图片已存入本地，发送时随请求上传")
	c.maybeSubmitAfterAttachmentsOnUI()
}

func (c *SessionController) failAttachmentOnUI(key, reason string) {
	items := append([]PendingAttachment{}, c.AttachmentsSig.Peek()...)
	found := false
	for i := range items {
		if items[i].Key == key {
			items[i].Status = AttachmentFailed
			items[i].Err = reason
			items[i].Blob = message.Blob{}
			found = true
			break
		}
	}
	if !found {
		return
	}
	c.submitAfterAttachments = false
	c.publishAttachmentsOnUI(items)
	c.ActionErrSig.Set("图片保存失败，未附加引用：" + reason)
}

// RetryAttachment retries one failed chip in place.
func (c *SessionController) RetryAttachment(key string) {
	items := append([]PendingAttachment{}, c.AttachmentsSig.Peek()...)
	for i := range items {
		if items[i].Key != key || items[i].Status != AttachmentFailed {
			continue
		}
		path := items[i].Path
		items[i].Status = AttachmentSaving
		items[i].Err = ""
		items[i].Blob = message.Blob{}
		c.publishAttachmentsOnUI(items)
		c.clearAttachmentFailureOnUI()
		if path != "" {
			go c.attachOneWorker(key, path)
		}
		return
	}
}

// RemoveAttachment removes one chip; a saved reference disappears from the
// pending draft list and is persisted with the next debounced SaveDraft.
func (c *SessionController) RemoveAttachment(key string) {
	items := append([]PendingAttachment{}, c.AttachmentsSig.Peek()...)
	out := items[:0]
	removedSaved := false
	removedPath := ""
	for _, it := range items {
		if it.Key == key {
			removedSaved = it.Status == AttachmentSaved
			removedPath = it.Path
			continue
		}
		out = append(out, it)
	}
	if len(out) == len(items) {
		return
	}
	c.publishAttachmentsOnUI(out)
	cleanupClipboardTempAttachment(removedPath)
	c.clearAttachmentFailureOnUI()
	if removedSaved {
		if len(out) == 0 && strings.HasPrefix(c.NoticeSig.Peek(), "图片已存入本地") {
			c.NoticeSig.Set("")
		}
		c.markLocalDraftChangedOnUI()
	}
	c.maybeSubmitAfterAttachmentsOnUI()
}

// removeSubmittedAttachmentsOnUI drops the chips carried by an accepted
// submission while keeping attachments added or still saving afterwards.
func (c *SessionController) removeSubmittedAttachmentsOnUI(submitted []message.Blob) bool {
	items := c.AttachmentsSig.Peek()
	if len(items) == 0 {
		if blobListEqual(c.PendingFilesSig.Peek(), submitted) {
			c.PendingFilesSig.Set([]message.Blob{})
			return false
		}
		return true
	}
	remaining := make([]message.Blob, len(submitted))
	copy(remaining, submitted)
	out := make([]PendingAttachment, 0, len(items))
	for _, it := range items {
		if it.Status == AttachmentSaved {
			consumed := false
			for i, b := range remaining {
				if b == it.Blob {
					remaining = append(remaining[:i], remaining[i+1:]...)
					consumed = true
					break
				}
			}
			if consumed {
				continue
			}
		}
		out = append(out, it)
	}
	c.publishAttachmentsOnUI(out)
	return len(out) > 0
}

// markLocalDraftChangedOnUI marks the current text + pending attachments as a
// local draft edit and schedules the debounced persistence pass.
func (c *SessionController) markLocalDraftChangedOnUI() {
	c.draftEditing = true
	c.scheduleDraftSaveOnUI()
}

// attachmentPreviewable limits the in-app image preview to image blobs tied to
// this session (OpenAttachment enforces blob visibility).
func attachmentPreviewable(b message.Blob) bool {
	if b.ID == "" {
		return false
	}
	switch strings.ToLower(b.MediaType) {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func attachmentPreviewUnsupported(b message.Blob) bool {
	return b.ID != "" && strings.HasPrefix(strings.ToLower(b.MediaType), "image/") && !attachmentPreviewable(b)
}

func (c *SessionController) closePreviewStreamOnUI() {
	if c.previewStream != nil {
		_ = c.previewStream.Close()
		c.previewStream = nil
	}
}

// OpenAttachmentPreview opens one session-visible image blob on a worker. The
// stream stays open while the preview is shown and closes on dismiss, tab
// switch or session close; a stale worker result is closed and never shown.
func (c *SessionController) OpenAttachmentPreview(b message.Blob, title string) {
	if c.closedOnUI || !attachmentPreviewable(b) {
		return
	}
	c.previewSeq++
	c.closePreviewStreamOnUI()
	seq := c.previewSeq
	if strings.TrimSpace(title) == "" {
		title = attachmentInfo{MediaType: b.MediaType, Size: b.Size}.label()
	}
	c.PreviewTitleSig.Set(title)
	c.PreviewErrSig.Set("")
	c.PreviewImgSig.Set(nil)
	c.PreviewLoadingSig.Set(true)
	c.PreviewOpenSig.Set(true)
	go c.previewAttachmentWorker(seq, b)
}

// DismissAttachmentPreviewOnUI closes the preview modal and releases the blob
// stream; in-flight decode results become stale and close their own stream.
func (c *SessionController) DismissAttachmentPreviewOnUI() {
	c.previewSeq++
	c.closePreviewStreamOnUI()
	c.PreviewOpenSig.Set(false)
	c.PreviewLoadingSig.Set(false)
	c.PreviewImgSig.Set(nil)
	c.PreviewErrSig.Set("")
	c.PreviewTitleSig.Set("")
}

func (c *SessionController) previewAttachmentWorker(seq uint64, b message.Blob) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, err := c.sess.OpenAttachment(ctx, b)
	if err != nil {
		c.postPreviewError(seq, "无法打开本地附件："+safeErrText(err))
		return
	}
	img, err := kui.LoadImage(rc)
	if err != nil {
		_ = rc.Close()
		c.postPreviewError(seq, "无法预览图片："+safeErrText(err))
		return
	}
	delivered := c.d.Post(func() {
		if c.closedOnUI || c.previewSeq != seq || !c.PreviewOpenSig.Peek() {
			_ = rc.Close()
			return
		}
		c.closePreviewStreamOnUI()
		c.previewStream = rc
		c.PreviewImgSig.Set(img)
		c.PreviewLoadingSig.Set(false)
		c.PreviewErrSig.Set("")
	})
	if !delivered {
		_ = rc.Close()
	}
}

func (c *SessionController) postPreviewError(seq uint64, msg string) {
	_ = c.d.Post(func() {
		if c.closedOnUI || c.previewSeq != seq || !c.PreviewOpenSig.Peek() {
			return
		}
		c.PreviewLoadingSig.Set(false)
		c.PreviewErrSig.Set(msg)
	})
}
