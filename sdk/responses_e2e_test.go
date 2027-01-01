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

func TestOpenAIResponsesBuiltInProtocolEndToEnd(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	t.Setenv("GAX_RESP_E2E_KEY", "resp-e2e-key")
	type capture struct {
		path string
		auth string
		body string
	}
	caps := make(chan capture, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		caps <- capture{path: r.URL.Path, auth: r.Header.Get("Authorization"), body: string(raw)}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"message\",\"id\":\"msg_e2e\",\"role\":\"assistant\",\"content\":[]}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"item_id\":\"msg_e2e\",\"delta\":\"responses \"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"item_id\":\"msg_e2e\",\"delta\":\"ok\"}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"id\":\"msg_e2e\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"responses ok\"}]}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_e2e\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"id\":\"msg_e2e\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"responses ok\"}]}],\"usage\":{\"input_tokens\":7,\"output_tokens\":2}}}\n\n")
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
		if p.APIType == "openai-responses" && p.DisplayName == "OpenAI Responses" {
			found = true
		}
	}
	if !found {
		t.Fatalf("built-in openai-responses protocol missing: %+v", cat.Protocols())
	}
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{
		ID: "resp-e2e", Name: "Responses", APIType: "openai-responses",
		Endpoint: srv.URL + "/v1", EnvVar: "GAX_RESP_E2E_KEY",
	}, 1)
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if _, err := cat.SaveModel(ctx, "resp-e2e", model.ModelSpec{ModelID: "gpt-resp-e2e", Name: "GPT Resp", ContextWindow: 50000, MaxOutput: 2048}, rev); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "resp-e2e/gpt-resp-e2e", Interactive: true})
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
	res := submitAndWait(t, sess, "resp-run", "hello responses")
	if res.Outcome != session.RunCompleted {
		t.Fatalf("run outcome: %+v", res)
	}
	select {
	case cap := <-caps:
		if cap.path != "/v1/responses" || cap.auth != "Bearer resp-e2e-key" {
			t.Fatalf("wire path/auth: %q %q", cap.path, cap.auth)
		}
		for _, want := range []string{`"model":"gpt-resp-e2e"`, `"max_output_tokens":2048`, `"stream":true`, `"store":false`, `"hello responses"`} {
			if !strings.Contains(cap.body, want) {
				t.Fatalf("request missing %s: %s", want, cap.body)
			}
		}
	default:
		t.Fatal("no wire request captured")
	}
}
