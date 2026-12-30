package ui

import (
	"testing"

	"github.com/amu/gax/internal/term"
	kui "github.com/amuluze/kite/ui"
)

func TestKeyEventToTermConversionsAndEncoding(t *testing.T) {
	cases := []struct {
		name string
		in   kui.KeyEvent
		want []byte
	}{
		{"enter", kui.KeyEvent{Key: "Enter"}, []byte("\r")},
		{"backspace", kui.KeyEvent{Key: "Backspace"}, []byte("\x7f")},
		{"tab", kui.KeyEvent{Key: "Tab"}, []byte("\t")},
		{"esc", kui.KeyEvent{Key: "Escape"}, []byte("\x1b")},
		{"ctrl-c chord", kui.KeyEvent{Key: "", Text: "c", Mods: kui.ModCtrl}, []byte("\x03")},
		{"ctrl-d chord", kui.KeyEvent{Key: "", Text: "d", Mods: kui.ModCtrl}, []byte("\x04")},
		{"printable a", kui.KeyEvent{Key: "", Text: "a"}, []byte("a")},
		{"cjk typed", kui.KeyEvent{Key: "", Text: "中"}, []byte("中")},
		{"shift-tab", kui.KeyEvent{Key: "Tab", Mods: kui.ModShift}, []byte("\x1b[Z")},
	}
	for _, tc := range cases {
		gotKey := KeyEventToTerm(tc.in)
		got := term.EncodeKeyEvent(gotKey, 0, false, '\x7f')
		if string(got) != string(tc.want) {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// Modifier mapping check.
	m := KeyEventToTerm(kui.KeyEvent{Key: "Left", Mods: kui.ModAlt | kui.ModShift})
	if m.Key != term.KeyLeft || m.Modifiers&(term.ModifierAlt|term.ModifierShift) != (term.ModifierAlt|term.ModifierShift) {
		t.Fatalf("alt+shift left mapping wrong: %+v", m)
	}
	// App cursor keys mode maps arrows to SS3.
	up := KeyEventToTerm(kui.KeyEvent{Key: "Up"})
	if b := term.EncodeKeyEvent(up, 0, true, '\x7f'); string(b) != "\x1bOA" {
		t.Fatalf("app cursor up = %q, want \\x1bOA", b)
	}
}
