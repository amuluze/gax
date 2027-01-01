package providers

import (
	"context"

	"github.com/amu/gax/sdk/model"
)

// denyAuthResolver rejects credential-bearing targets when no AuthResolver was
// injected. API keys are supplied by the encrypted SQLite credential store
// through Runtime.Providers() bindings, never read from process environment.
type denyAuthResolver struct{}

func (denyAuthResolver) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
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
	return model.Credential{}, &model.Error{Category: model.ErrorAuth, Replayable: false, Attempts: 0}
}
