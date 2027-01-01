package sdk_test

import (
	"context"
	"os"
	"strings"

	"github.com/amu/gax/sdk/model"
)

// testEnvAuth is a test-only resolver preserving legacy env-seeded fixtures;
// production runtimes use the encrypted SQLite credential store by default.
type testEnvAuth struct{}

func (testEnvAuth) HasCredential(ctx context.Context, source string) bool {
	_, err := (testEnvAuth{}).Resolve(ctx, model.TargetDescriptor{CredentialSource: source})
	return err == nil
}

func (testEnvAuth) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
	if err := ctx.Err(); err != nil {
		return model.Credential{}, err
	}
	src := target.CredentialSource
	if src == "" || src == "none" {
		if src == "" {
			src = "none"
		}
		return model.Credential{Source: src}, nil
	}
	if strings.HasPrefix(src, "env:") {
		name := strings.TrimPrefix(src, "env:")
		if name != "" {
			if val, ok := os.LookupEnv(name); ok && val != "" {
				return model.Credential{Source: src, Kind: "api-key", Value: val}, nil
			}
		}
	}
	return model.Credential{}, &model.Error{Category: model.ErrorAuth, Replayable: false, Attempts: 0}
}
