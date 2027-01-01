package catalog

import (
	"context"
	"os"
	"strings"

	"github.com/amu/gax/sdk/model"
)

// envTestAuth is test-only: production Catalog always receives the encrypted
// SQLite resolver from Runtime, never env-based credentials.
type envTestAuth struct{}

func (envTestAuth) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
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

func (envTestAuth) HasCredential(ctx context.Context, source string) bool {
	_, err := (envTestAuth{}).Resolve(ctx, model.TargetDescriptor{CredentialSource: source})
	return err == nil
}
