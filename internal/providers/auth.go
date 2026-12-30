package providers

import (
	"context"
	"os"
	"strings"

	"github.com/amu/gax/sdk/model"
)

// EnvAuthResolver resolves credentials referenced by target.CredentialSource
// from process environment variables at request time.
type EnvAuthResolver struct{}

func NewEnvAuthResolver() model.AuthResolver {
	return EnvAuthResolver{}
}

func (EnvAuthResolver) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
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
