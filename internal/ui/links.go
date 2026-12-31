package ui

import (
	"context"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"

	kui "github.com/amuluze/kite/ui"
	kmd "github.com/amuluze/kite/ui/markdown"
)

// markdownNode builds a Markdown block whose link clicks go through the
// desktop http/https allowlist (and AppOptions.OpenURL when injected for tests).
func (a *DesktopApp) markdownNode(source string) *kui.Node {
	return kmd.Markdown(source, kmd.Options{OnLink: a.openLinkOnUI})
}

// markdownNodeFunc renders Markdown from a reactive text source so streaming
// fragments update only changed blocks instead of rebuilding the row node.
func (a *DesktopApp) markdownNodeFunc(source func() string) *kui.Node {
	return kmd.Markdown(source, kmd.Options{OnLink: a.openLinkOnUI})
}

// normalizeExternalHTTPURL allows only absolute http/https URLs with a host and
// no control characters. Model-authored Markdown is untrusted: non-web schemes
// (file:, data:, javascript:, custom app schemes) must never reach LaunchServices.
func normalizeExternalHTTPURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.String(), true
	default:
		return "", false
	}
}

// openLinkOnUI runs on the UI thread (Markdown Span.OnClick or Engine URLOpener).
func (a *DesktopApp) openLinkOnUI(raw string) {
	u, ok := normalizeExternalHTTPURL(raw)
	if !ok {
		if a.AppNoticeSig != nil {
			a.AppNoticeSig.Set("已忽略非 http/https 链接")
		}
		return
	}
	if a.opts.OpenURL != nil {
		a.opts.OpenURL(u)
		return
	}
	openSystemHTTPURL(u)
}

// openSystemHTTPURL launches the OS URL handler in a background goroutine so the
// UI thread never blocks on LaunchServices. It captures no Engine, Node or Signal.
func openSystemHTTPURL(u string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		tool := "open"
		if runtime.GOOS != "darwin" {
			tool = "xdg-open"
		}
		_ = exec.CommandContext(ctx, tool, u).Run()
	}()
}
