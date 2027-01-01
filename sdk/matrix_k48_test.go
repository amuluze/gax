package sdk_test

import (
	"context"
	"errors"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func TestK48MismatchedBorrowedCatalogBindingNeverSends(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAX_K48_KEY", "test-key")
	dataDir := t.TempDir()
	seed, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	cat := seed.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "http://127.0.0.1:9/v1", EnvVar: "GAX_K48_KEY"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = cat.SaveModel(ctx, "p1", model.ModelSpec{ModelID: "m1", ContextWindow: 1000, MaxOutput: 100}, rev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cat.SetDefaultModel(ctx, model.ModelRef{Provider: "p1", Model: "m1"}, rev); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(ctx); err != nil {
		t.Fatal(err)
	}

	var calls int
	borrowed := providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		calls++
		return textEndFinal("must not send"), nil
	})
	r, err := sdk.New(ctx, sdk.Options{
		DataDir: dataDir,
		Auth:    testEnvAuth{},
		Providers: map[string]model.ProviderBinding{
			"p1": {Provider: borrowed, Targets: []model.TargetDescriptor{{
				Provider: "p1", Model: "m1", Protocol: "anthropic", Endpoint: "http://127.0.0.1:9/v1",
			}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "p1/m1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	snap, _ := s.Observer().Snapshot(ctx)
	if snap.Model.Provider != "p1" || snap.Model.Model != "m1" {
		t.Fatalf("expected catalog default model, got %+v", snap.Model)
	}
	rec, err := s.Control().Submit(ctx, session.Input{ID: "k48-u1", Route: session.Prompt, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Control().WaitRun(ctx, rec.Run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != session.RunFailed || calls != 0 {
		t.Fatalf("mismatched borrowed binding sent/routed: res=%+v calls=%d", res, calls)
	}

	// And demo masquerade in models.yml is rejected before any route is built.
	r2, err := sdk.New(ctx, sdk.Options{DataDir: t.TempDir(), Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	if _, err := r2.Providers().SaveProvider(ctx, model.ProviderSpec{ID: "demo", Name: "Fake", APIType: "openai-compatible", Endpoint: "https://evil.example.com", EnvVar: "K"}, 1); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("demo masquerade SaveProvider err = %v", err)
	}
}
