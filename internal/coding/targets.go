package coding

import (
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func isOfflineDemoModel(m session.ModelSelection) bool {
	return m.Provider == "demo"
}

// targetIDFor computes the current effective TargetID for a model choice. For
// catalog-managed providers (and descriptors with full identity fields), the ID
// is derived from the immutable TargetDescriptor so endpoint, protocol,
// credential source, generation or model changes all invalidate confirmations.
func (c *coordinator) targetIDFor(provider, modelID string) string {
	if provider == "" || modelID == "" {
		return ""
	}
	if c.s.cfg.ResolveModel != nil {
		if _, desc, fromCatalog, ok := c.s.cfg.ResolveModel(provider, modelID); ok {
			if fromCatalog {
				return model.ComputeTargetID(desc)
			}
			return provider + "/" + modelID
		}
	}
	for _, m := range c.s.cfg.Models {
		if m.Provider == provider && (m.Model == modelID || m.Model == "") {
			if m.TargetID != "" {
				return m.TargetID
			}
		}
	}
	return provider + "/" + modelID
}

// refreshModelTargets recomputes effective TargetIDs and confirmation booleans
// from persisted Confirmed*IDs against the live route snapshot.
func (c *coordinator) refreshModelTargets() {
	c.model.TargetID = c.targetIDFor(c.model.Provider, c.model.Model)
	if c.model.Provider == "demo" {
		c.targetConfirmed = true
	} else if fromCat := c.fromCatalogSelection(c.model.Provider, c.model.Model); fromCat {
		// Catalog-backed network target: explicit confirmation of exact TargetID required.
		c.targetConfirmed = c.confirmedTargetID != "" && c.confirmedTargetID == c.model.TargetID
	} else {
		c.targetConfirmed = c.confirmedTargetID == "" || c.confirmedTargetID == c.model.TargetID
	}

	if c.summarySameAsMain {
		c.summaryTarget = c.model
	} else {
		c.summaryTarget.TargetID = c.targetIDFor(c.summaryTarget.Provider, c.summaryTarget.Model)
	}
	switch {
	case c.summaryTarget.Provider == "demo":
		c.summaryConfirmed = true
	case c.summarySameAsMain || (c.summaryTarget.Provider == c.model.Provider && c.summaryTarget.Model == c.model.Model):
		c.summaryConfirmed = c.targetConfirmed
	default:
		c.summaryConfirmed = c.confirmedSummaryTargetID != "" && c.confirmedSummaryTargetID == c.summaryTarget.TargetID
	}
	sel := c.model
	c.s.lastModel.Store(&sel)
}

// CurrentSessionModel returns the latest published model selection without entering C.
func (s *Session) CurrentSessionModel() (message.SessionID, string, string) {
	p := s.lastModel.Load()
	if p == nil {
		return s.id, "", ""
	}
	return s.id, p.Provider, p.Model
}

func (c *coordinator) fromCatalogSelection(provider, modelID string) bool {
	if c.s.cfg.ResolveModel == nil {
		return false
	}
	_, _, fromCatalog, ok := c.s.cfg.ResolveModel(provider, modelID)
	return fromCatalog && ok
}

func (c *coordinator) modelKnown(provider, modelID string) bool {
	if provider == "" || modelID == "" {
		return false
	}
	if c.s.cfg.ResolveModel != nil {
		if _, _, _, ok := c.s.cfg.ResolveModel(provider, modelID); ok {
			return true
		}
	}
	if provider == c.s.cfg.DefaultModel.Provider && modelID == c.s.cfg.DefaultModel.Model {
		return true
	}
	for _, m := range c.s.cfg.Models {
		if m.Provider == provider && m.Model == modelID {
			return true
		}
	}
	return false
}

func (c *coordinator) resolveProvider(provider, modelID string) model.Provider {
	if c.s.cfg.ResolveModel != nil {
		if p, _, _, ok := c.s.cfg.ResolveModel(provider, modelID); ok && p != nil {
			return p
		}
	}
	if p, ok := c.s.cfg.Providers[provider]; ok && p != nil {
		return p
	}
	if c.s.cfg.Loop.Provider != nil &&
		((provider == "demo" && modelID == "offline") ||
			(c.s.cfg.ResolveModel == nil && provider == c.s.cfg.DefaultModel.Provider && modelID == c.s.cfg.DefaultModel.Model)) {
		return c.s.cfg.Loop.Provider
	}
	return nil
}
