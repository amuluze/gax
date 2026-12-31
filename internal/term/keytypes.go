// Package term is the local VT screen model, parser, search and key encoding
// core ported from motty internal/term at commit
// e9d9521e788975a5b9b8efe755b2b03e24f5e8bc (Apache-2.0; see
// third_party/motty/LICENSE). The upstream gfx key types are replaced by the
// local types in this file so package term has zero GUI or Kite dependencies.
package term

// Key is one normalized, platform-independent keyboard identity.
type Key uint16

const (
	KeyUnknown Key = iota
	KeyTab
	KeyEnter
	KeySpace
	KeyEscape
	KeyLeft
	KeyRight
	KeyUp
	KeyDown
	KeyHome
	KeyEnd
	KeyBackspace
	KeyDelete
	KeyPageUp
	KeyPageDown
	KeyInsert
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
	KeyShiftLeft
	KeyShiftRight
	KeyControlLeft
	KeyControlRight
	KeyAltLeft
	KeyAltRight
	KeyMetaLeft
	KeyMetaRight
	KeyCapsLock
)

// IsModifier reports whether the key is one of the modifier keys.
func (key Key) IsModifier() bool { return key >= KeyShiftLeft && key <= KeyMetaRight }

// Modifier is the modifier bit the key sets while held, zero for other keys.
func (key Key) Modifier() Modifiers {
	if !key.IsModifier() {
		return 0
	}
	return Modifiers(1) << ((key - KeyShiftLeft) / 2)
}

// Modifiers is a bitset of active keyboard modifiers.
type Modifiers uint8

const (
	ModifierShift Modifiers = 1 << iota
	ModifierControl
	ModifierAlt
	ModifierMeta
)

// Win32Key is the Windows console INPUT_RECORD data of a key event.
type Win32Key struct {
	VirtualKey   uint16
	ScanCode     uint16
	Unicode      uint16
	ControlState uint16
	Repeat       uint16
}

// KeyEvent is a raw terminal key event. Key names special keys; for printable
// chords Key is KeyUnknown and Text/Typed carry the character text.
type KeyEvent struct {
	Key       Key
	Modifiers Modifiers
	Repeat    bool
	Release   bool
	Text      string
	Typed     string
	AltGr     bool
	Win32     Win32Key
}
