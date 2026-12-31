package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

// Live provider verification is opt-in. Without the named environment
// variables these tests skip and never open a network connection. They use
// the real HTTPS endpoints and real credentials through EnvAuthResolver; no
// secret values or response bodies are logged or written to disk.
//
// Run (after exporting credentials in your shell):
//
//	GAX_LIVE_ANTHROPIC_KEY=... GAX_LIVE_ANTHROPIC_MODEL=... \
//	  go test ./internal/providers -run 'TestLiveAnthropic' -v -count=1
//
//	GAX_LIVE_OPENAI_KEY=... GAX_LIVE_OPENAI_BASE=https://api.openai.com/v1 \
//	GAX_LIVE_OPENAI_MODEL=... \
//	  go test ./internal/providers -run 'TestLiveOpenAICompatible' -v -count=1

const liveRequestTimeout = 90 * time.Second

func requireLiveEnv(t *testing.T, names ...string) map[string]string {
	t.Helper()
	values := make(map[string]string, len(names))
	var missing []string
	for _, name := range names {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			missing = append(missing, name)
			continue
		}
		values[name] = v
	}
	if len(missing) > 0 {
		t.Skipf("live provider verification 未执行: set %s to run", strings.Join(missing, ", "))
	}
	return values
}

func liveEndpoint(t *testing.T, envName, defaultEndpoint string) string {
	t.Helper()
	if ep := strings.TrimSpace(os.Getenv(envName)); ep != "" {
		return ep
	}
	if defaultEndpoint == "" {
		t.Skipf("live provider verification 未执行: set %s to run", envName)
	}
	return defaultEndpoint
}

func liveTimeoutContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), liveRequestTimeout)
}

func runLivePlainRequest(t *testing.T, label string, fac model.ProtocolFactory, apiType, endpoint, envVar, modelID string) {
	t.Helper()
	spec := model.ProviderSpec{
		ID:       "live-" + label,
		Name:     "Live " + label,
		APIType:  apiType,
		Endpoint: endpoint,
		EnvVar:   envVar,
	}
	b := bindFor(t, fac, spec, modelID)

	ctx, cancel := liveTimeoutContext(t)
	defer cancel()

	req := model.Request{
		Model:       modelID,
		MaxAttempts: 1,
		Attempt:     1,
		MaxOutput:   256,
		Deadline:    time.Now().Add(liveRequestTimeout),
		History: []message.Message{{
			Role:  "user",
			Parts: []message.Part{message.Text("Reply with the single word: pong.")},
		}},
	}
	var streamed strings.Builder
	fin, err := b.Provider.Generate(ctx, req, func(d model.Delta) error {
		if d.Kind == "text" {
			streamed.WriteString(d.Fragment)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("live %s plain request failed: %v", label, err)
	}
	if fin.Attempts != 1 {
		t.Fatalf("live %s plain request attempts=%d, want 1", label, fin.Attempts)
	}
	if fin.Stop != model.StopEnd {
		t.Fatalf("live %s plain request stop=%s, want %s", label, fin.Stop, model.StopEnd)
	}
	var assistantText strings.Builder
	for _, p := range fin.Assistant.Parts {
		if txt, ok := p.(message.Text); ok {
			assistantText.WriteString(string(txt))
		}
	}
	if assistantText.Len() == 0 {
		t.Fatalf("live %s plain request returned no assistant text", label)
	}
	t.Logf("live %s plain request ok: stop=%s attempts=%d streamed_bytes=%d text_bytes=%d",
		label, fin.Stop, fin.Attempts, streamed.Len(), assistantText.Len())
}

func runLiveImageToolResult(t *testing.T, label string, fac model.ProtocolFactory, apiType, endpoint, envVar, modelID string) {
	t.Helper()
	spec := model.ProviderSpec{
		ID:       "live-" + label,
		Name:     "Live " + label,
		APIType:  apiType,
		Endpoint: endpoint,
		EnvVar:   envVar,
	}
	b := bindFor(t, fac, spec, modelID)

	pngBytes := livePixelPNG(t)
	sum := sha256.Sum256(pngBytes)
	blob := message.Blob{
		ID:        hex.EncodeToString(sum[:]),
		MediaType: "image/png",
		Size:      int64(len(pngBytes)),
	}
	callID := message.CallID("call_live_image_1")

	ctx, cancel := liveTimeoutContext(t)
	defer cancel()

	req := model.Request{
		Model:       modelID,
		MaxAttempts: 1,
		Attempt:     1,
		MaxOutput:   256,
		Deadline:    time.Now().Add(liveRequestTimeout),
		Attachments: liveBlobReader{blob.ID: pngBytes},
		Tools: []model.ToolSpec{{
			Name:        "read_image",
			Description: "Read a PNG image from disk.",
			Schema:      `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		}},
		History: []message.Message{
			{Role: "user", Parts: []message.Part{message.Text("Use the image returned by the tool result.")}},
			{Role: "assistant", Parts: []message.Part{
				message.Call{ID: callID, Name: "read_image", Arguments: `{"path":"pixel.png"}`},
			}},
			{Role: "tool", Parts: []message.Part{
				message.Result{For: callID, Status: message.ResultOK, Text: "pixel.png", Images: []message.Attachment{{Ref: blob}}},
			}},
			{Role: "user", Parts: []message.Part{message.Text("Reply with the single word: ok.")}},
		},
	}
	fin, err := b.Provider.Generate(ctx, req, func(model.Delta) error { return nil })
	if err != nil {
		t.Fatalf("live %s image tool-result request failed: %v", label, err)
	}
	if fin.Attempts != 1 {
		t.Fatalf("live %s image tool-result attempts=%d, want 1", label, fin.Attempts)
	}
	if fin.Stop == model.StopError || fin.Stop == model.StopCanceled {
		t.Fatalf("live %s image tool-result stop=%s", label, fin.Stop)
	}
	if len(fin.Assistant.Parts) == 0 {
		t.Fatalf("live %s image tool-result returned no assistant content", label)
	}
	t.Logf("live %s image tool-result ok: stop=%s attempts=%d parts=%d",
		label, fin.Stop, fin.Attempts, len(fin.Assistant.Parts))
}

type liveBlobReader map[string][]byte

func (r liveBlobReader) Open(ctx context.Context, blob message.Blob) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, ok := r[blob.ID]
	if !ok {
		return nil, errors.New("blob not found")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func livePixelPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func TestLiveAnthropicPlainRequest(t *testing.T) {
	env := requireLiveEnv(t, "GAX_LIVE_ANTHROPIC_KEY", "GAX_LIVE_ANTHROPIC_MODEL")
	endpoint := liveEndpoint(t, "GAX_LIVE_ANTHROPIC_BASE", "https://api.anthropic.com")
	runLivePlainRequest(t, "anthropic", AnthropicFactory(), "anthropic", endpoint, "GAX_LIVE_ANTHROPIC_KEY", env["GAX_LIVE_ANTHROPIC_MODEL"])
}

func TestLiveAnthropicImageToolResult(t *testing.T) {
	env := requireLiveEnv(t, "GAX_LIVE_ANTHROPIC_KEY", "GAX_LIVE_ANTHROPIC_MODEL")
	endpoint := liveEndpoint(t, "GAX_LIVE_ANTHROPIC_BASE", "https://api.anthropic.com")
	runLiveImageToolResult(t, "anthropic", AnthropicFactory(), "anthropic", endpoint, "GAX_LIVE_ANTHROPIC_KEY", env["GAX_LIVE_ANTHROPIC_MODEL"])
}

func TestLiveOpenAICompatiblePlainRequest(t *testing.T) {
	env := requireLiveEnv(t, "GAX_LIVE_OPENAI_KEY", "GAX_LIVE_OPENAI_BASE", "GAX_LIVE_OPENAI_MODEL")
	runLivePlainRequest(t, "openai-compatible", OpenAICompatibleFactory(), "openai-compatible", env["GAX_LIVE_OPENAI_BASE"], "GAX_LIVE_OPENAI_KEY", env["GAX_LIVE_OPENAI_MODEL"])
}

func TestLiveOpenAICompatibleImageToolResult(t *testing.T) {
	env := requireLiveEnv(t, "GAX_LIVE_OPENAI_KEY", "GAX_LIVE_OPENAI_BASE", "GAX_LIVE_OPENAI_MODEL")
	runLiveImageToolResult(t, "openai-compatible", OpenAICompatibleFactory(), "openai-compatible", env["GAX_LIVE_OPENAI_BASE"], "GAX_LIVE_OPENAI_KEY", env["GAX_LIVE_OPENAI_MODEL"])
}
