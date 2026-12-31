package ui

import (
	"strconv"
	"strings"

	"github.com/amu/gax/internal/term"
	kui "github.com/amuluze/kite/ui"
)

// KeyEventToTerm converts a Kite ui.KeyEvent into an internal/term KeyEvent.
// Printable text (including Ctrl+letter chords where Key=="" and Text holds the
// unmodified letter) maps to term.KeyUnknown with Text set and Typed set only
// for unmodified/Shift-only input, matching terminal EncodeKeyEvent expectations.
func KeyEventToTerm(ev kui.KeyEvent) term.KeyEvent {
	mods := term.Modifiers(0)
	if ev.Mods&kui.ModShift != 0 {
		mods |= term.ModifierShift
	}
	if ev.Mods&kui.ModCtrl != 0 {
		mods |= term.ModifierControl
	}
	if ev.Mods&kui.ModAlt != 0 {
		mods |= term.ModifierAlt
	}
	if ev.Mods&kui.ModCmd != 0 {
		mods |= term.ModifierMeta
	}
	out := term.KeyEvent{Modifiers: mods, Repeat: ev.Repeat}
	if k, ok := namedTermKey(ev.Key); ok {
		out.Key = k
		if ev.Text != "" && (mods&(term.ModifierControl|term.ModifierMeta|term.ModifierAlt) != 0) {
			out.Text = ev.Text
		}
		return out
	}
	if ev.Key != "" {
		// Unknown named key (for example modifier-only key) — pass through if recognized below.
		switch strings.ToLower(ev.Key) {
		case "shift":
			out.Key = term.KeyShiftLeft
			return out
		case "control", "ctrl":
			out.Key = term.KeyControlLeft
			return out
		case "alt", "option":
			out.Key = term.KeyAltLeft
			return out
		case "meta", "cmd", "command", "super":
			out.Key = term.KeyMetaLeft
			return out
		}
	}
	out.Key = term.KeyUnknown
	if ev.Text != "" {
		out.Text = ev.Text
		if mods&(term.ModifierControl|term.ModifierAlt|term.ModifierMeta) == 0 {
			out.Typed = ev.Text
		}
	}
	return out
}

func namedTermKey(name string) (term.Key, bool) {
	switch name {
	case "Enter":
		return term.KeyEnter, true
	case "Tab":
		return term.KeyTab, true
	case "Escape":
		return term.KeyEscape, true
	case "Backspace":
		return term.KeyBackspace, true
	case "Delete":
		return term.KeyDelete, true
	case "Insert":
		return term.KeyInsert, true
	case "Up":
		return term.KeyUp, true
	case "Down":
		return term.KeyDown, true
	case "Left":
		return term.KeyLeft, true
	case "Right":
		return term.KeyRight, true
	case "Home":
		return term.KeyHome, true
	case "End":
		return term.KeyEnd, true
	case "PageUp":
		return term.KeyPageUp, true
	case "PageDown":
		return term.KeyPageDown, true
	case "Space", " ":
		return term.KeySpace, true
	}
	if strings.HasPrefix(name, "F") {
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 12 {
			return term.Key(term.KeyF1 + term.Key(n-1)), true
		}
	}
	return 0, false
}

// IsShortcutChord reports Cmd/Ctrl chords handled by the app rather than PTY text input.
func IsShortcutChord(ev kui.KeyEvent) bool {
	return ev.Mods&(kui.ModCmd|kui.ModCtrl) != 0 && ev.Key == "" && strings.TrimSpace(ev.Text) != "" ||
		ev.Mods&(kui.ModCmd) != 0
}
