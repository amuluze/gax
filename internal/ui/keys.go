package ui

import (
	"github.com/amu/gax/internal/term"
	"github.com/amuluze/kite/ui/terminal"
)

// termKeys maps the view's named keys onto internal/term's identities; both
// zero values are the unknown key.
var termKeys = map[terminal.Key]term.Key{
	terminal.KeyEnter:      term.KeyEnter,
	terminal.KeyTab:        term.KeyTab,
	terminal.KeySpace:      term.KeySpace,
	terminal.KeyEscape:     term.KeyEscape,
	terminal.KeyBackspace:  term.KeyBackspace,
	terminal.KeyDelete:     term.KeyDelete,
	terminal.KeyInsert:     term.KeyInsert,
	terminal.KeyLeft:       term.KeyLeft,
	terminal.KeyRight:      term.KeyRight,
	terminal.KeyUp:         term.KeyUp,
	terminal.KeyDown:       term.KeyDown,
	terminal.KeyHome:       term.KeyHome,
	terminal.KeyEnd:        term.KeyEnd,
	terminal.KeyPageUp:     term.KeyPageUp,
	terminal.KeyPageDown:   term.KeyPageDown,
	terminal.KeyShiftLeft:  term.KeyShiftLeft,
	terminal.KeyShiftRight: term.KeyShiftRight,
	terminal.KeyCtrlLeft:   term.KeyControlLeft,
	terminal.KeyCtrlRight:  term.KeyControlRight,
	terminal.KeyAltLeft:    term.KeyAltLeft,
	terminal.KeyAltRight:   term.KeyAltRight,
	terminal.KeyMetaLeft:   term.KeyMetaLeft,
	terminal.KeyMetaRight:  term.KeyMetaRight,
}

// toTermKeyEvent converts kite/ui/terminal's normalized key into the
// internal/term event its encoder expects.
func toTermKeyEvent(ev terminal.KeyEvent) term.KeyEvent {
	var mods term.Modifiers
	if ev.Mods&terminal.Shift != 0 {
		mods |= term.ModifierShift
	}
	if ev.Mods&terminal.Ctrl != 0 {
		mods |= term.ModifierControl
	}
	if ev.Mods&terminal.Alt != 0 {
		mods |= term.ModifierAlt
	}
	if ev.Mods&terminal.Meta != 0 {
		mods |= term.ModifierMeta
	}
	key := termKeys[ev.Key]
	if ev.Key >= terminal.KeyF1 && ev.Key <= terminal.KeyF12 {
		key = term.KeyF1 + term.Key(ev.Key-terminal.KeyF1)
	}
	return term.KeyEvent{Key: key, Modifiers: mods, Repeat: ev.Repeat, Text: ev.Text, Typed: ev.Typed}
}
