package sdk_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type trackedStream struct {
	io.ReadCloser
	cnt *atomic.Int32
}

func (t *trackedStream) Close() error {
	err := t.ReadCloser.Close()
	t.cnt.Add(-1)
	return err
}

type openTrackingBlobs struct {
	journal.BlobStore
	open *atomic.Int32
}

func (b *openTrackingBlobs) OpenBlob(ctx context.Context, sid message.SessionID, ref message.Blob) (io.ReadCloser, error) {
	rc, err := b.BlobStore.OpenBlob(ctx, sid, ref)
	if err != nil {
		return nil, err
	}
	b.open.Add(1)
	return &trackedStream{ReadCloser: rc, cnt: b.open}, nil
}

func TestK25AttachmentReaderScopeLeakAndExpiry(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	dataDir := t.TempDir()
	f, err := os.Create(filepath.Join(cwd, "auth.png"))
	if err != nil {
		t.Fatal(err)
	}
	_ = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	f.Close()
	var otherBuf bytes.Buffer
	_ = png.Encode(&otherBuf, image.NewRGBA(image.Rect(0, 0, 9, 7)))

	backend, err := store.New(filepath.Join(dataDir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	var openStreams atomic.Int32
	blobs := &openTrackingBlobs{BlobStore: backend, open: &openStreams}

	m := &scriptModel{}
	var leaked model.AttachmentReader
	var leakedBlob message.Blob
	var auditBlob message.Blob
	var sessID message.SessionID

	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "c-img", Name: "read", Arguments: `{"path":"auth.png"}`}), nil
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if req.Attachments == nil {
			t.Error("expected non-nil Attachments reader for visible image result")
			return textEndFinal("no reader"), nil
		}
		var imgRef message.Blob
		for _, msg := range req.History {
			for _, p := range msg.Parts {
				if r, ok := p.(message.Result); ok {
					for _, im := range r.Images {
						imgRef = im.Ref
					}
				}
			}
		}
		if imgRef.ID == "" {
			t.Error("tool result did not carry image ref")
			return textEndFinal("no image ref"), nil
		}
		// Real Blob present in session BlobStore but never referenced by any visible image/attachment.
		auditBlob, err = backend.Put(ctx, sessID, "image/png", bytes.NewReader(otherBuf.Bytes()))
		if err != nil {
			t.Errorf("Put audit blob failed: %v", err)
			return textEndFinal("put failed"), nil
		}
		if auditBlob.ID == imgRef.ID {
			t.Error("audit blob content-address matched visible image (test fixture bug)")
		}
		if rc, err := req.Attachments.Open(ctx, auditBlob); err == nil {
			rc.Close()
			t.Error("unreferenced audit/raw blob was readable via Request.Attachments")
		}
		// Forged size must be rejected even for the right Blob ID.
		badSize := imgRef
		badSize.Size++
		if rc, err := req.Attachments.Open(ctx, badSize); err == nil {
			rc.Close()
			t.Error("forged size attachment Open succeeded")
		}
		// Open valid image and LEAK the stream; closeAll must reclaim it.
		rc, err := req.Attachments.Open(ctx, imgRef)
		if err != nil {
			t.Errorf("valid visible image Open failed: %v", err)
		} else {
			_, _ = io.ReadAll(rc)
			leaked = req.Attachments
			leakedBlob = imgRef
		}
		return textEndFinal("turn with image done"), nil
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		// Next turn gets a fresh reader; old leaked reader is expired.
		if leaked != nil {
			if rc, err := leaked.Open(ctx, leakedBlob); err == nil {
				rc.Close()
				t.Error("stale attachment reader remained usable after request ended")
			}
		}
		return textEndFinal("next turn ok"), nil
	})

	r, err := sdk.New(ctx, sdk.Options{
		DataDir: dataDir, Store: backend, Meta: backend, Blobs: blobs,
		Providers: map[string]model.ProviderBinding{"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "fake/model", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	sessID = s.ID()
	enableToolsForTest(t, s)

	res1 := submitAndWait(t, s, "k25-a", "read authorized png")
	if res1.Outcome != session.RunCompleted {
		t.Fatalf("first run failed: %+v", res1)
	}
	if openStreams.Load() != 0 {
		t.Fatalf("leaked attachment stream not closed at request end: open=%d", openStreams.Load())
	}
	if leaked == nil || auditBlob.ID == "" {
		t.Fatal("expected test scenario to exercise leaked stream and audit blob")
	}
	if rc, err := leaked.Open(ctx, leakedBlob); err == nil {
		rc.Close()
		t.Fatal("expired attachment reader opened after run")
	}
	res2 := submitAndWait(t, s, "k25-b", "follow up")
	if res2.Outcome != session.RunCompleted {
		t.Fatalf("second run failed: %+v", res2)
	}
}

func TestK36OverflowCompactionOnceAndStopsSecondOverflowS5a(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	pushMainTurns(m, 8)
	var mainCalls, summaryCalls atomic.Int32
	m.push(func(context.Context, model.Request) (model.Final, error) {
		mainCalls.Add(1)
		return model.Final{}, &model.Error{Category: model.ErrorContextOverflow, Replayable: true, Attempts: 1}
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		summaryCalls.Add(1)
		return textEndFinal("溢出前压缩摘要ONLY"), nil
	})
	var retrySawSummary atomic.Bool
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		mainCalls.Add(1)
		if countTextInMessages(req.History, "溢出前压缩摘要ONLY") >= 1 {
			retrySawSummary.Store(true)
		}
		// Second overflow: must NOT compact a second time.
		return model.Final{}, &model.Error{Category: model.ErrorContextOverflow, Replayable: true, Attempts: 1}
	})
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	defer s.Close(context.Background())
	runMainTurns(t, s, "OVF_BASE", 8, 0)

	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "ovf-1", Route: session.Prompt, Text: "trigger overflow"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Control().WaitRun(t.Context(), rec.Run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != session.RunFailed || res.Reason != "context_overflow" {
		t.Fatalf("second overflow should fail with context_overflow: %+v", res)
	}
	if mainCalls.Load() != 2 || summaryCalls.Load() != 1 || !retrySawSummary.Load() {
		t.Fatalf("overflow compact once violated: mainCalls=%d summaryCalls=%d retrySawSummary=%v", mainCalls.Load(), summaryCalls.Load(), retrySawSummary.Load())
	}
	if n := len(compactionItems(t, s)); n != 1 {
		t.Fatalf("expected exactly 1 overflow compaction entry, got %d", n)
	}
}
