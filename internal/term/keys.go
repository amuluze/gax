package term

import (
	"strconv"
	"unicode/utf8"
)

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
)

// Modifiers is a bitset of active keyboard modifiers.
type Modifiers uint8

const (
	ModifierShift Modifiers = 1 << iota
	ModifierControl
	ModifierAlt
	ModifierMeta
)

// IsModifier reports whether key is a modifier-only key.
func (key Key) IsModifier() bool {
	return key >= KeyShiftLeft
}

// Modifier returns the Modifiers bit for a modifier-only key.
func (key Key) Modifier() Modifiers {
	switch key {
	case KeyShiftLeft, KeyShiftRight:
		return ModifierShift
	case KeyControlLeft, KeyControlRight:
		return ModifierControl
	case KeyAltLeft, KeyAltRight:
		return ModifierAlt
	case KeyMetaLeft, KeyMetaRight:
		return ModifierMeta
	}
	return 0
}

// KeyEvent is a raw terminal key event. Named keys use Key; printable
// chords keep Key Unknown and carry the character in Text/Typed.
type KeyEvent struct {
	Key       Key
	Modifiers Modifiers
	Repeat    bool
	Release   bool
	Text      string
	Typed     string
}

// CtrlByte maps an ASCII rune to the control byte a terminal sends for
// Ctrl+<rune>.
func CtrlByte(r rune) byte {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1
	case r == ' ' || r == '@' || r == '2':
		return 0
	case r >= '[' && r <= '_':
		return byte(r-'[') + 27
	case r == '?':
		return 0x7f
	}
	return byte(r) & 0x1f
}

func modParam(m Modifiers) int {
	n := 1
	if m&ModifierShift != 0 {
		n++
	}
	if m&ModifierAlt != 0 {
		n += 2
	}
	if m&ModifierControl != 0 {
		n += 4
	}
	if m&ModifierMeta != 0 {
		n += 8
	}
	return n
}

// EncodeKey encodes key with text using the classic xterm sequence rules.
func EncodeKey(key Key, modifiers Modifiers, text string, appCursorKeys bool, backspace byte) []byte {
	return EncodeKeyEvent(KeyEvent{Key: key, Modifiers: modifiers, Text: text}, 0, appCursorKeys, backspace)
}

// EncodeKeyEvent encodes one key event using the active keyboard protocol.
// flags is the kitty keyboard protocol bitset.
func EncodeKeyEvent(event KeyEvent, flags uint32, appCursorKeys bool, backspace byte) []byte {
	return encodeKeyEvent(event, flags, 0, appCursorKeys, backspace)
}

// EncodeKeyEventWithModifyOtherKeys encodes one key event honoring both the
// kitty keyboard protocol flags and xterm modifyOtherKeys mode.
func EncodeKeyEventWithModifyOtherKeys(event KeyEvent, flags uint32, modifyOtherKeys uint8, appCursorKeys bool, backspace byte) []byte {
	return encodeKeyEvent(event, flags, modifyOtherKeys, appCursorKeys, backspace)
}

func encodeKeyEvent(event KeyEvent, flags uint32, modifyOtherKeys uint8, appCursorKeys bool, backspace byte) []byte {
	if event.Key.IsModifier() {
		return nil
	}
	mods := event.Modifiers
	if event.Release && flags == 0 {
		return nil
	}

	if b := kittyKeyEvent(event, flags); b != nil {
		return b
	}

	if event.Key == KeyUnknown {
		text := event.Text
		if text == "" {
			text = event.Typed
		}
		if text == "" {
			return nil
		}
		if modifyOtherKeys > 0 && (mods&(ModifierControl|ModifierAlt) != 0 || modifyOtherKeys >= 2) {
			if b := modifyOtherKeyEvent(event, mods, text, modifyOtherKeys); b != nil {
				return b
			}
		}
		if mods&ModifierControl != 0 {
			r, _ := utf8.DecodeRuneInString(text)
			out := []byte{CtrlByte(r)}
			if mods&(ModifierAlt|ModifierMeta) != 0 {
				out = append([]byte{0x1b}, out...)
			}
			return out
		}
		out := []byte(text)
		if mods&(ModifierAlt|ModifierMeta) != 0 {
			out = append([]byte{0x1b}, out...)
		}
		return out
	}

	if b := classicKeyEvent(event, mods, appCursorKeys, backspace); b != nil {
		return b
	}
	return nil
}

func kittyKeyEvent(event KeyEvent, flags uint32) []byte {
	if flags == 0 {
		return nil
	}
	// With no enhanced flags, leave plain printable text to the classic path.
	if event.Key == KeyUnknown {
		if flags&8 == 0 && event.Modifiers&(ModifierControl|ModifierAlt|ModifierMeta) == 0 {
			return nil
		}
		text := event.Text
		if text == "" {
			text = event.Typed
		}
		if text == "" {
			return nil
		}
		r, _ := utf8.DecodeRuneInString(text)
		return kittySequence(int(r), event, flags)
	}
	cp, ok := kittyCodepoint(event.Key)
	if !ok {
		return nil
	}
	return kittySequence(cp, event, flags)
}

func kittySequence(cp int, event KeyEvent, flags uint32) []byte {
	mod := modParam(event.Modifiers)
	eventType := 1
	if event.Release {
		eventType = 3
	} else if event.Repeat {
		eventType = 2
	}
	out := []byte("\x1b[")
	out = strconv.AppendInt(out, int64(cp), 10)
	switch {
	case mod == 1 && eventType == 1:
	case eventType != 1:
		out = append(out, ';')
		out = strconv.AppendInt(out, int64(mod), 10)
		out = append(out, ':')
		out = strconv.AppendInt(out, int64(eventType), 10)
	default:
		out = append(out, ';')
		out = strconv.AppendInt(out, int64(mod), 10)
	}
	out = append(out, 'u')
	return out
}

func kittyCodepoint(key Key) (int, bool) {
	switch key {
	case KeyEnter:
		return 13, true
	case KeyTab:
		return 9, true
	case KeyEscape:
		return 27, true
	case KeyBackspace:
		return 127, true
	case KeySpace:
		return 32, true
	case KeyUp:
		return 57419, true
	case KeyDown:
		return 57420, true
	case KeyLeft:
		return 57417, true
	case KeyRight:
		return 57418, true
	case KeyPageUp:
		return 57421, true
	case KeyPageDown:
		return 57422, true
	case KeyHome:
		return 57423, true
	case KeyEnd:
		return 57424, true
	case KeyInsert:
		return 57425, true
	case KeyDelete:
		return 57427, true
	}
	if key >= KeyF1 && key <= KeyF12 {
		return 57364 + int(key-KeyF1), true
	}
	return 0, false
}

func modifyOtherKeyEvent(event KeyEvent, mods Modifiers, text string, mode uint8) []byte {
	if event.Key != KeyUnknown {
		return nil
	}
	r, _ := utf8.DecodeRuneInString(text)
	mod := modParam(mods)
	if mod == 1 && len(text) == 1 && mode < 2 {
		return nil
	}
	out := []byte("\x1b[27;")
	out = strconv.AppendInt(out, int64(mod), 10)
	out = append(out, ';')
	out = strconv.AppendInt(out, int64(r), 10)
	out = append(out, '~')
	return out
}

func classicKeyEvent(event KeyEvent, mods Modifiers, appCursor bool, backspace byte) []byte {
	mod := modParam(mods)
	shift := mods&ModifierShift != 0
	alt := mods&(ModifierAlt|ModifierMeta) != 0

	switch event.Key {
	case KeyEnter:
		if alt {
			return []byte("\x1b\r")
		}
		return []byte("\r")
	case KeyTab:
		if shift {
			return []byte("\x1b[Z")
		}
		if alt {
			return []byte("\x1b\t")
		}
		return []byte("\t")
	case KeyBackspace:
		if backspace == 0 {
			backspace = 0x7f
		}
		if mods&ModifierControl != 0 {
			if alt {
				return []byte{0x1b, 0x08}
			}
			return []byte{0x08}
		}
		if alt {
			return []byte{0x1b, backspace}
		}
		return []byte{backspace}
	case KeyEscape:
		if alt {
			return []byte("\x1b\x1b")
		}
		return []byte("\x1b")
	case KeySpace:
		if mods&ModifierControl != 0 {
			out := []byte{0}
			if alt {
				out = append([]byte{0x1b}, out...)
			}
			return out
		}
		if alt {
			return []byte("\x1b ")
		}
		return []byte(" ")
	}

	if final, ok := cursorFinal(event.Key); ok {
		if mods == 0 && appCursor {
			return []byte{0x1b, 'O', final}
		}
		return csiKey(final, 0, mod)
	}
	if code, ok := tildeCode(event.Key); ok {
		return csiKey('~', code, mod)
	}
	if final, ok := functionFinal(event.Key); ok {
		if mods == 0 {
			return []byte{0x1b, 'O', final}
		}
		return csiKey(final, 1, mod)
	}
	return nil
}

func cursorFinal(key Key) (byte, bool) {
	switch key {
	case KeyUp:
		return 'A', true
	case KeyDown:
		return 'B', true
	case KeyRight:
		return 'C', true
	case KeyLeft:
		return 'D', true
	case KeyHome:
		return 'H', true
	case KeyEnd:
		return 'F', true
	}
	return 0, false
}

func tildeCode(key Key) (int, bool) {
	switch key {
	case KeyInsert:
		return 2, true
	case KeyDelete:
		return 3, true
	case KeyPageUp:
		return 5, true
	case KeyPageDown:
		return 6, true
	case KeyF5:
		return 15, true
	case KeyF6:
		return 17, true
	case KeyF7:
		return 18, true
	case KeyF8:
		return 19, true
	case KeyF9:
		return 20, true
	case KeyF10:
		return 21, true
	case KeyF11:
		return 23, true
	case KeyF12:
		return 24, true
	}
	return 0, false
}

func functionFinal(key Key) (byte, bool) {
	switch key {
	case KeyF1:
		return 'P', true
	case KeyF2:
		return 'Q', true
	case KeyF3:
		return 'R', true
	case KeyF4:
		return 'S', true
	}
	return 0, false
}

func csiKey(final byte, code int, mod int) []byte {
	out := []byte("\x1b[")
	if code != 0 {
		out = strconv.AppendInt(out, int64(code), 10)
		if mod > 1 {
			out = append(out, ';')
			out = strconv.AppendInt(out, int64(mod), 10)
		}
		out = append(out, final)
		return out
	}
	if mod > 1 {
		out = append(out, '1', ';')
		out = strconv.AppendInt(out, int64(mod), 10)
	}
	out = append(out, final)
	return out
}

// EncodePaste wraps text in bracketed-paste markers when bracketed is true.
func EncodePaste(text string, bracketed bool) []byte {
	if !bracketed {
		return []byte(text)
	}
	out := make([]byte, 0, len(text)+12)
	out = append(out, "\x1b[200~"...)
	out = append(out, text...)
	out = append(out, "\x1b[201~"...)
	return out
}

// CommandLineEdit reports the line-editing command a modifier chord means
// when the terminal is in a plain command line.
func CommandLineEdit(key Key, modifiers Modifiers) (string, bool) {
	switch key {
	case KeyLeft:
		if modifiers&ModifierAlt != 0 {
			return "backward-word", true
		}
		return "backward-char", true
	case KeyRight:
		if modifiers&ModifierAlt != 0 {
			return "forward-word", true
		}
		return "forward-char", true
	case KeyBackspace:
		if modifiers&ModifierAlt != 0 {
			return "backward-kill-word", true
		}
		return "backward-delete-char", true
	case KeyDelete:
		return "delete-char", true
	case KeyHome:
		return "beginning-of-line", true
	case KeyEnd:
		return "end-of-line", true
	}
	return "", false
}
