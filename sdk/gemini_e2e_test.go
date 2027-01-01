package sdk_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func TestGeminiBuiltInProtocolEndToEnd(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	t.Setenv("GAX_GEMINI_E2E_KEY", "gemini-e2e-key")
	type capture struct {
		path  string
		query string
		key   string
		body  string
	}
	caps := make(chan capture, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		caps <- capture{path: r.URL.Path, query: r.URL.RawQuery, key: r.Header.Get("x-goog-api-key"), body: string(raw)}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"gemini \"}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":7,\"candidatesTokenCount\":2}}\n\n")
	}))
	defer srv.Close()

	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(t.TempDir(), "data"), Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	found := false
	for _, p := range cat.Protocols() {
		if p.APIType == "gemini" && p.DisplayName == "Gemini" {
			found = true
		}
	}
	if !found {
		t.Fatalf("built-in gemini protocol missing: %+v", cat.Protocols())
	}
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{
		ID: "gem-e2e", Name: "Gemini", APIType: "gemini",
		Endpoint: srv.URL + "/v1beta", EnvVar: "GAX_GEMINI_E2E_KEY",
	}, 1)
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if _, err := cat.SaveModel(ctx, "gem-e2e", model.ModelSpec{ModelID: "gemini-e2e", Name: "Gemini E2E", ContextWindow: 50000, MaxOutput: 2048}, rev); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "gem-e2e/gemini-e2e", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	snap, err := sess.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatalf("ConfirmTarget: %v", err)
	}
	res := submitAndWait(t, sess, "gemini-run", "hello gemini")
	if res.Outcome != session.RunCompleted {
		select {
		case cap := <-caps:
			snap, _ := sess.Observer().Snapshot(ctx)
			t.Fatalf("run outcome: %+v wire=%+v failed=%+v", res, cap, snap.FailedStreams)
		default:
			t.Fatalf("run outcome: %+v (no wire request)", res)
		}
	}
	select {
	case cap := <-caps:
		if cap.path != "/v1beta/models/gemini-e2e:streamGenerateContent" || cap.query != "alt=sse" || cap.key != "gemini-e2e-key" {
			t.Fatalf("wire path/query/key: %q %q %q", cap.path, cap.query, cap.key)
		}
		for _, want := range []string{`"maxOutputTokens":2048`, `"hello gemini"`} {
			if !strings.Contains(cap.body, want) {
				t.Fatalf("request missing %s: %s", want, cap.body)
			}
		}
	default:
		t.Fatal("no wire request captured")
	}
}
