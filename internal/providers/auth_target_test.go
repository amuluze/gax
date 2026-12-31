package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/sdk/model"
)

type recordingAuth struct {
	got []model.TargetDescriptor
	err error
}

func (r *recordingAuth) Resolve(ctx context.Context, t model.TargetDescriptor) (model.Credential, error) {
	r.got = append(r.got, t)
	if r.err != nil {
		return model.Credential{}, r.err
	}
	return model.Credential{Source: t.CredentialSource, Kind: "bearer", Value: "secret-token-123"}, nil
}

func TestCustomAuthResolverReceivesFrozenTargetPerModelAndNoLeak(t *testing.T) {
	var httpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	spec := model.ProviderSpec{ID: "mp", Name: "MP", APIType: "openai-compatible", Endpoint: srv.URL + "/v1", EnvVar: "IGNORED_FOR_CUSTOM_AUTH"}
	targets := []model.TargetDescriptor{
		{Provider: "mp", Model: "m1", Protocol: "openai-compatible", Endpoint: model.NormalizeEndpoint(spec.Endpoint), CredentialSource: "env:IGNORED_FOR_CUSTOM_AUTH", Generation: "g1"},
		{Provider: "mp", Model: "m2", Protocol: "openai-compatible", Endpoint: model.NormalizeEndpoint(spec.Endpoint), CredentialSource: "env:IGNORED_FOR_CUSTOM_AUTH", Generation: "g2"},
	}
	ra := &recordingAuth{}
	b, err := OpenAICompatibleFactory().New(context.Background(), spec, targets, ra)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating caller's slice after New must not alter frozen binding targets.
	targets[1].CredentialSource = "env:HACKED"
	if _, err := b.Provider.Generate(context.Background(), model.Request{Model: "m2", MaxOutput: 64, MaxAttempts: 1, Attempt: 1}, nil); err != nil {
		t.Fatalf("m2 generate failed: %v", err)
	}
	if len(ra.got) != 1 || ra.got[0].CredentialSource != "env:IGNORED_FOR_CUSTOM_AUTH" || ra.got[0].Generation != "g2" {
		t.Fatalf("AuthResolver did not receive frozen target for m2: %+v", ra.got)
	}
	// Factory must reject input targets whose CredentialSource contradicts spec.EnvVar.
	badIn := append([]model.TargetDescriptor(nil), b.Targets...)
	badIn[0].CredentialSource = "env:DIFFERENT_VAR"
	if _, err := OpenAICompatibleFactory().New(context.Background(), spec, badIn, ra); err == nil {
		t.Fatal("factory accepted mismatched CredentialSource target")
	}

	// Resolver error containing secret must not surface in public error text or Unwrap chain.
	ra2 := &recordingAuth{err: errors.New("bad credential sk-super-secret-999")}
	b3, err := OpenAICompatibleFactory().New(context.Background(), spec, b.Targets, ra2)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b3.Provider.Generate(context.Background(), model.Request{Model: "m1", MaxOutput: 64, MaxAttempts: 1, Attempt: 1}, nil)
	if err == nil {
		t.Fatal("expected auth resolver error")
	}
	for _, s := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err)} {
		if strings.Contains(s, "sk-super-secret-999") {
			t.Fatalf("secret leaked in public error string: %s", s)
		}
	}
	if errors.Unwrap(err) != nil {
		t.Fatal("public model.Error exposed unwrap chain")
	}
	// Only the one successful HTTP request above must have reached the network.
	if httpHits.Load() != 1 {
		t.Fatalf("expected exactly 1 network hit, got %d", httpHits.Load())
	}
}
