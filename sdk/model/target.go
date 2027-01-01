package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// NormalizeEndpoint canonicalizes non-secret endpoint strings for binding checks.
func NormalizeEndpoint(endpoint string) string {
	return strings.TrimRight(strings.TrimSpace(endpoint), "/")
}

// CredentialSourceForEnv maps a credential identifier (historically stored as
// models.yml env_var) to the public non-secret source label key used in the
// credential database. It never causes gax to read the process environment.
func CredentialSourceForEnv(envVar string) string {
	if envVar == "" {
		return "none"
	}
	return "env:" + envVar
}

// ComputeTargetID derives the confirmation TargetID from the full immutable
// TargetDescriptor (provider, model, protocol, endpoint, credential source,
// generation). Changing any of these changes TargetID without exposing secrets.
func ComputeTargetID(d TargetDescriptor) string {
	b, _ := json.Marshal(struct {
		Provider, Model, Protocol, Endpoint, CredentialSource, Generation string
	}{d.Provider, d.Model, d.Protocol, d.Normalized(), d.CredentialSource, d.Generation})
	sum := sha256.Sum256(b)
	return d.Provider + "/" + d.Model + "@" + hex.EncodeToString(sum[:16])
}

func (d TargetDescriptor) Normalized() string {
	return NormalizeEndpoint(d.Endpoint)
}
