// Package providers implements the built-in model protocol adapters.
//
// URL join rules (after trimming trailing slashes from spec.Endpoint):
//   - Anthropic: an endpoint already ending in /messages is used as-is; one
//     ending in /v1 gets /messages appended; any other gets /v1/messages appended.
//   - OpenAI-compatible: an endpoint already ending in /chat/completions is used
//     as-is; otherwise /chat/completions is appended (so server.URL maps to
//     /chat/completions and server.URL+"/v1" maps to /v1/chat/completions).
//   - OpenAI Responses: an endpoint already ending in /responses is used as-is;
//     otherwise /responses is appended (so server.URL maps to /responses and
//     server.URL+"/v1" maps to /v1/responses).
//   - Gemini: an endpoint ending in /models is kept as-is; otherwise /models is
//     appended, followed by /{model}:streamGenerateContent?alt=sse (or
//     :generateContent for non-stream callers).
package providers

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/amu/gax/sdk/model"
)

var sharedHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
	},
}

func httpClient(clients []*http.Client) *http.Client {
	if len(clients) > 0 && clients[0] != nil {
		return clients[0]
	}
	return sharedHTTPClient
}

func validateBindingTargets(spec model.ProviderSpec, targets []model.TargetDescriptor, demo bool) ([]model.TargetDescriptor, map[string]model.TargetDescriptor, error) {
	if spec.ID == "" || spec.APIType == "" {
		return nil, nil, fmt.Errorf("%w: missing provider id or api type", model.ErrCatalogInvalid)
	}
	wantEndpoint := model.NormalizeEndpoint(spec.Endpoint)
	if !demo {
		u, err := url.Parse(strings.TrimSpace(spec.Endpoint))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, nil, fmt.Errorf("%w: invalid endpoint", model.ErrCatalogInvalid)
		}
	}
	wantCred := model.CredentialSourceForEnv(spec.EnvVar)
	copied := make([]model.TargetDescriptor, len(targets))
	copy(copied, targets)
	byModel := make(map[string]model.TargetDescriptor, len(copied))
	for _, t := range targets {
		if t.Provider != spec.ID || t.Protocol != spec.APIType {
			return nil, nil, fmt.Errorf("%w: target provider or protocol mismatch", model.ErrCatalogInvalid)
		}
		if model.NormalizeEndpoint(t.Endpoint) != wantEndpoint {
			return nil, nil, fmt.Errorf("%w: target endpoint mismatch", model.ErrCatalogInvalid)
		}
		if !demo && t.Endpoint == "" {
			return nil, nil, fmt.Errorf("%w: empty target endpoint", model.ErrCatalogInvalid)
		}
		credOK := t.CredentialSource == wantCred
		if demo && spec.EnvVar == "" && (t.CredentialSource == "none" || t.CredentialSource == "") {
			credOK = true
		}
		if !credOK {
			return nil, nil, fmt.Errorf("%w: target credential source mismatch", model.ErrCatalogInvalid)
		}
		byModel[t.Model] = t
	}
	return copied, byModel, nil
}

type wireProvider struct {
	spec     model.ProviderSpec
	targets  map[string]model.TargetDescriptor
	auth     model.AuthResolver
	client   *http.Client
	protocol string
}

func (p *wireProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	t, ok := p.targets[req.Model]
	if !ok || req.MaxAttempts != 1 {
		return model.Final{}, &model.Error{Category: model.ErrorUnsupported, Replayable: false, Attempts: 0}
	}
	cred, err := p.auth.Resolve(ctx, t)
	if err != nil {
		var me *model.Error
		if asModelError(err, &me) {
			if me.Attempts != 0 {
				cp := *me
				cp.Attempts = 0
				return model.Final{}, &cp
			}
			return model.Final{}, err
		}
		return model.Final{}, &model.Error{Category: model.ErrorAuth, Replayable: false, Attempts: 0}
	}
	if cred.Source == "" {
		cred.Source = t.CredentialSource
	}
	switch p.protocol {
	case "anthropic":
		return p.generateAnthropic(ctx, t, cred, req, emit)
	case "openai-responses":
		return p.generateOpenAIResponses(ctx, t, cred, req, emit)
	case "gemini":
		return p.generateGemini(ctx, t, cred, req, emit)
	default:
		return p.generateOpenAI(ctx, t, cred, req, emit)
	}
}

func AnthropicFactory(clients ...*http.Client) model.ProtocolFactory {
	return model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "anthropic", DisplayName: "Anthropic"},
		New: func(ctx context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			if spec.APIType != "anthropic" {
				return model.ProviderBinding{}, fmt.Errorf("%w: api type mismatch", model.ErrCatalogInvalid)
			}
			copied, byModel, err := validateBindingTargets(spec, targets, false)
			if err != nil {
				return model.ProviderBinding{}, err
			}
			if auth == nil {
				auth = denyAuthResolver{}
			}
			return model.ProviderBinding{
				Provider: &wireProvider{spec: spec, targets: byModel, auth: auth, client: httpClient(clients), protocol: "anthropic"},
				Targets:  copied,
			}, nil
		},
	}
}

func OpenAICompatibleFactory(clients ...*http.Client) model.ProtocolFactory {
	return model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-compatible", DisplayName: "OpenAI 兼容"},
		New: func(ctx context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			if spec.APIType != "openai-compatible" {
				return model.ProviderBinding{}, fmt.Errorf("%w: api type mismatch", model.ErrCatalogInvalid)
			}
			copied, byModel, err := validateBindingTargets(spec, targets, false)
			if err != nil {
				return model.ProviderBinding{}, err
			}
			if auth == nil {
				auth = denyAuthResolver{}
			}
			return model.ProviderBinding{
				Provider: &wireProvider{spec: spec, targets: byModel, auth: auth, client: httpClient(clients), protocol: "openai-compatible"},
				Targets:  copied,
			}, nil
		},
	}
}

// OpenAIResponsesFactory registers the built-in OpenAI Responses protocol.
func OpenAIResponsesFactory(clients ...*http.Client) model.ProtocolFactory {
	return model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-responses", DisplayName: "OpenAI Responses"},
		New: func(ctx context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			if spec.APIType != "openai-responses" {
				return model.ProviderBinding{}, fmt.Errorf("%w: api type mismatch", model.ErrCatalogInvalid)
			}
			copied, byModel, err := validateBindingTargets(spec, targets, false)
			if err != nil {
				return model.ProviderBinding{}, err
			}
			if auth == nil {
				auth = denyAuthResolver{}
			}
			return model.ProviderBinding{
				Provider: &wireProvider{spec: spec, targets: byModel, auth: auth, client: httpClient(clients), protocol: "openai-responses"},
				Targets:  copied,
			}, nil
		},
	}
}

// GeminiFactory registers the built-in Gemini protocol.
func GeminiFactory(clients ...*http.Client) model.ProtocolFactory {
	return model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "gemini", DisplayName: "Gemini"},
		New: func(ctx context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			if spec.APIType != "gemini" {
				return model.ProviderBinding{}, fmt.Errorf("%w: api type mismatch", model.ErrCatalogInvalid)
			}
			copied, byModel, err := validateBindingTargets(spec, targets, false)
			if err != nil {
				return model.ProviderBinding{}, err
			}
			if auth == nil {
				auth = denyAuthResolver{}
			}
			return model.ProviderBinding{
				Provider: &wireProvider{spec: spec, targets: byModel, auth: auth, client: httpClient(clients), protocol: "gemini"},
				Targets:  copied,
			}, nil
		},
	}
}

func DemoFactory() model.ProtocolFactory {
	return model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "demo", DisplayName: "Demo"},
		New: func(ctx context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			if spec.APIType != "demo" || spec.Endpoint != "" || spec.EnvVar != "" {
				return model.ProviderBinding{}, fmt.Errorf("%w: invalid demo spec", model.ErrCatalogInvalid)
			}
			copied, _, err := validateBindingTargets(spec, targets, true)
			if err != nil {
				return model.ProviderBinding{}, err
			}
			return model.ProviderBinding{Provider: Demo{}, Targets: copied}, nil
		},
	}
}
