package term

import (
	"strconv"
	"unicode/utf8"
)

// The kitty keyboard protocol's progressive enhancement flags. Every one of
// them is implemented; bits a future version adds are ignored.
const kittySupportedFlags = 0x1f

// kittyMaxStack bounds the push stack of one screen, so a program cannot grow
// it without limit.
const kittyMaxStack = 32

// KeyboardFlags returns the kitty keyboard enhancement flags of the active
// screen: the value the program would get from CSI ? u.
func (t *Terminal) KeyboardFlags() uint32 { return t.scr.kittyFlags }

// ModifyOtherKeys returns xterm's terminal-wide modifyOtherKeys level (0, 1 or
// 2): the value the program would get from CSI ? 4 m.
func (t *Terminal) ModifyOtherKeys() uint8 { return t.modifyOtherKeys }

// ResetKeyboard drops the terminal's negotiated keyboard protocol modes and
// stacks. A terminal keeps them across a reconnect, so a new shell must start
// from the defaults instead of inheriting a program's negotiation.
func (t *Terminal) ResetKeyboard() {
	for _, screen := range []*screen{&t.main, &t.alt} {
		screen.kittyFlags = 0
		screen.kittyStack = screen.kittyStack[:0]
	}
	t.modifyOtherKeys = 0
}

// setModifyOtherKeys applies xterm's XTMODKEYS (CSI > Pp ; Pv m). Only
// resource 4 (modifyOtherKeys) is tracked; omitting parameters resets it to 0.
func (t *Terminal) setModifyOtherKeys() {
	if t.np == 0 {
		t.modifyOtherKeys = 0
		return
	}
	if t.arg(0, -1) != 4 {
		return
	}
	if t.np < 2 {
		t.modifyOtherKeys = 0
		return
	}
	level := t.arg(1, 0)
	if level < 0 || level > 2 {
		return
	}
	t.modifyOtherKeys = uint8(level)
}

// disableModifyOtherKeys applies xterm's "Disable key modifier options"
// (CSI > Pp n, resource value -1). Omitting Pp defaults to resource 2
// (modifyFunctionKeys), so only an explicit resource 4 disables
// modifyOtherKeys.
func (t *Terminal) disableModifyOtherKeys() {
	for i := 0; i < t.np; i++ {
		if t.arg(i, 2) == 4 {
			t.modifyOtherKeys = 0
		}
	}
}

// answerModifyOtherKeys answers XTQMODKEYS (CSI ? 4 m) with CSI > 4 ; level m.
func (t *Terminal) answerModifyOtherKeys() {
	b := append(t.scratch[:0], "\x1b[>4;"...)
	b = strconv.AppendUint(b, uint64(t.modifyOtherKeys), 10)
	t.send(append(b, 'm'))
}

// answerKittyFlags answers CSI ? u with the active screen's flags.
func (t *Terminal) answerKittyFlags() {
	b := append(t.scratch[:0], "\x1b[?"...)
	b = strconv.AppendUint(b, uint64(t.scr.kittyFlags), 10)
	t.send(append(b, 'u'))
}

// kittySet applies CSI = flags ; mode u. Mode 1 replaces the flags, 2 adds
// them, 3 removes them; an omitted or unknown mode replaces them, as the
// protocol's default is 1.
func (t *Terminal) kittySet(flags uint32, mode int) {
	flags &= kittySupportedFlags
	switch mode {
	case 2:
		t.scr.kittyFlags |= flags
	case 3:
		t.scr.kittyFlags &^= flags
	default:
		t.scr.kittyFlags = flags
	}
}

// kittyPush applies CSI > flags u: save the current flags, then make flags
// current. A full stack evicts its oldest entry.
func (t *Terminal) kittyPush(flags uint32) {
	flags &= kittySupportedFlags
	screen := t.scr
	screen.kittyStack = append(screen.kittyStack, screen.kittyFlags)
	if len(screen.kittyStack) > kittyMaxStack {
		copy(screen.kittyStack, screen.kittyStack[1:])
		screen.kittyStack = screen.kittyStack[:kittyMaxStack]
	}
	screen.kittyFlags = flags
}

// kittyPop applies CSI < number u. Popping empties the stack, or asking for
// more entries than it holds, resets the flags.
func (t *Terminal) kittyPop(count int) {
	screen := t.scr
	for ; count > 0 && len(screen.kittyStack) > 0; count-- {
		screen.kittyFlags = screen.kittyStack[len(screen.kittyStack)-1]
		screen.kittyStack = screen.kittyStack[:len(screen.kittyStack)-1]
	}
	if len(screen.kittyStack) == 0 {
		screen.kittyFlags = 0
	}
}

// EncodeKeyEvent turns one key event into the bytes a program reading the
// terminal expects. flags is the active screen's kitty keyboard enhancement
// flags; with no flags it is exactly EncodeKey with backspace for its key.
// Application shortcut ownership is decided by the caller, not the encoder.
func EncodeKeyEvent(event KeyEvent, flags uint32, appCursorKeys bool, backspace byte) []byte {
	return EncodeKeyEventWithModifyOtherKeys(event, flags, 0, appCursorKeys, backspace)
}

// EncodeKeyEventWithModifyOtherKeys turns one key event into the bytes a
// program reading the terminal expects, honoring kitty keyboard enhancement
// flags first, then xterm modifyOtherKeys (levels 1 and 2), and finally legacy
// xterm encoding.
func EncodeKeyEventWithModifyOtherKeys(event KeyEvent, flags uint32, modifyOtherKeys uint8, appCursorKeys bool, backspace byte) []byte {
	flags &= kittySupportedFlags
	if flags == 0 {
		if event.Release {
			return nil
		}
		if modifyOtherKeys > 0 {
			if seq := encodeModifyOtherKey(event, modifyOtherKeys, backspace); seq != nil {
				return seq
			}
		}
		// Raw printable keys carry their shifted text in Typed; legacy text
		// events do not set it, so this only matters across a mode change.
		if event.Key == KeyUnknown && event.Typed != "" && event.Modifiers&(ModifierControl|ModifierAlt|ModifierMeta) == 0 {
			return []byte(event.Typed)
		}
		return EncodeKey(event.Key, event.Modifiers, keyTextForEncoding(event), appCursorKeys, backspace)
	}
	if event.Key.IsModifier() && flags&8 == 0 {
		return nil
	}
	if event.Release && flags&2 == 0 {
		return nil
	}

	named, namedOK := kittyNamedKey(event.Key)
	textCode, textOK := kittyTextCode(event.Key, event.Text)
	if !namedOK && !textOK {
		return nil
	}
	code := textCode
	if namedOK {
		code = named.code
	}
	// Unmodified Enter, Tab and Backspace keep their legacy bytes unless the
	// program asked for all keys as escape codes, so a shell still understands
	// them after a program that changed the mode exits. With Shift, Alt or
	// Control they have no legacy form to preserve, and programs such as Codex
	// tell Shift+Enter (newline) from Enter (submit) only by its escape code.
	plain := event.Modifiers&(ModifierShift|ModifierAlt|ModifierControl|ModifierMeta) == 0
	exception := plain && (event.Key == KeyEnter || event.Key == KeyTab || event.Key == KeyBackspace)
	if namedOK && exception && flags&8 == 0 {
		if event.Release {
			return nil
		}
		return EncodeKey(event.Key, event.Modifiers, event.Text, appCursorKeys, backspace)
	}
	csiu := kittyUsesCSI(event, flags, namedOK, exception)
	eventType, includeEvent := 1, flags&2 != 0
	if includeEvent && event.Release {
		eventType = 3
	} else if includeEvent && event.Repeat {
		eventType = 2
	}
	mods := kittyModifiers(event.Modifiers)

	if !csiu {
		if event.Release {
			return nil
		}
		if namedOK {
			return EncodeKey(event.Key, event.Modifiers, event.Text, appCursorKeys, backspace)
		}
		text := event.Typed
		if text == "" {
			text = event.Text
		}
		if text == "" {
			return nil
		}
		if event.Modifiers&(ModifierControl|ModifierAlt) != 0 {
			return EncodeKey(event.Key, event.Modifiers, keyTextForEncoding(event), appCursorKeys, backspace)
		}
		return []byte(text)
	}

	if namedOK && named.final != 0 {
		return appendKittyFunctional(nil, named.final, 0, false, mods, eventType, includeEvent)
	}
	if namedOK && named.tilde {
		return appendKittyFunctional(nil, 0, named.code, true, mods, eventType, includeEvent)
	}

	shifted, hasShifted := 0, false
	if flags&4 != 0 && !namedOK && event.Modifiers&ModifierShift != 0 && event.Typed != "" {
		if character, size := utf8.DecodeRuneInString(event.Typed); size == len(event.Typed) && character != utf8.RuneError && int(character) != code {
			shifted, hasShifted = int(character), true
		}
	}
	text := ""
	if flags&16 != 0 && flags&8 != 0 && !event.Release {
		text = kittyTextCodepoints(event.Typed)
	}
	return appendKittyCSI(nil, code, shifted, hasShifted, mods, eventType, includeEvent, text, text != "")
}

// kittyUsesCSI reports whether a key event must use the kitty escape form
// rather than legacy bytes.
func kittyUsesCSI(event KeyEvent, flags uint32, named, exception bool) bool {
	if flags&8 != 0 || event.Modifiers&ModifierMeta != 0 {
		return true
	}
	if named {
		// Unmodified Enter, Tab and Backspace are the protocol's legacy
		// exceptions.
		if exception {
			return false
		}
		return flags&(1|2) != 0
	}
	return flags&1 != 0 && event.Modifiers&(ModifierControl|ModifierAlt) != 0
}

// kittyNamedKey maps a non-text key to its kitty functional code or final.
type kittyKeySpec struct {
	code  int
	final byte
	tilde bool
}

func kittyNamedKey(key Key) (kittyKeySpec, bool) {
	switch key {
	case KeyEscape:
		return kittyKeySpec{code: 27}, true
	case KeyEnter:
		return kittyKeySpec{code: 13}, true
	case KeyTab:
		return kittyKeySpec{code: 9}, true
	case KeyBackspace:
		return kittyKeySpec{code: 127}, true
	case KeyUp:
		return kittyKeySpec{code: 1, final: 'A'}, true
	case KeyDown:
		return kittyKeySpec{code: 1, final: 'B'}, true
	case KeyRight:
		return kittyKeySpec{code: 1, final: 'C'}, true
	case KeyLeft:
		return kittyKeySpec{code: 1, final: 'D'}, true
	case KeyHome:
		return kittyKeySpec{code: 1, final: 'H'}, true
	case KeyEnd:
		return kittyKeySpec{code: 1, final: 'F'}, true
	case KeyInsert:
		return kittyKeySpec{code: 2, tilde: true}, true
	case KeyDelete:
		return kittyKeySpec{code: 3, tilde: true}, true
	case KeyPageUp:
		return kittyKeySpec{code: 5, tilde: true}, true
	case KeyPageDown:
		return kittyKeySpec{code: 6, tilde: true}, true
	case KeyF1:
		return kittyKeySpec{code: 1, final: 'P'}, true
	case KeyF2:
		return kittyKeySpec{code: 1, final: 'Q'}, true
	case KeyF3:
		return kittyKeySpec{code: 1, final: 'R'}, true
	case KeyF4:
		return kittyKeySpec{code: 1, final: 'S'}, true
	case KeyF5, KeyF6, KeyF7, KeyF8, KeyF9, KeyF10, KeyF11, KeyF12:
		return kittyKeySpec{code: functionNumbers[key-KeyF5], tilde: true}, true
	case KeyShiftLeft:
		return kittyKeySpec{code: 57441}, true
	case KeyShiftRight:
		return kittyKeySpec{code: 57447}, true
	case KeyControlLeft:
		return kittyKeySpec{code: 57442}, true
	case KeyControlRight:
		return kittyKeySpec{code: 57448}, true
	case KeyAltLeft:
		return kittyKeySpec{code: 57443}, true
	case KeyAltRight:
		return kittyKeySpec{code: 57449}, true
	case KeyMetaLeft:
		return kittyKeySpec{code: 57444}, true
	case KeyMetaRight:
		return kittyKeySpec{code: 57450}, true
	}
	return kittyKeySpec{}, false
}

// kittyTextCode is the unshifted Unicode code point of a key that types text.
func kittyTextCode(key Key, text string) (int, bool) {
	if key == KeySpace {
		return ' ', true
	}
	if key != KeyUnknown || text == "" {
		return 0, false
	}
	character, size := utf8.DecodeRuneInString(text)
	if size == 0 || character == utf8.RuneError && size == 1 {
		return 0, false
	}
	return int(character), true
}

// kittyModifiers encodes the six modifiers the protocol knows, plus the four
// it adds; Viva's Meta bit is the protocol's super on every platform.
func kittyModifiers(modifiers Modifiers) int {
	value := 1
	if modifiers&ModifierShift != 0 {
		value += 1
	}
	if modifiers&ModifierAlt != 0 {
		value += 2
	}
	if modifiers&ModifierControl != 0 {
		value += 4
	}
	if modifiers&ModifierMeta != 0 {
		value += 8
	}
	return value
}

// appendKittyCSI appends CSI code[:shifted][;mods[:event]][;text]u.
func appendKittyCSI(dst []byte, code, shifted int, hasShifted bool, mods, eventType int, includeEvent bool, text string, includeText bool) []byte {
	dst = append(dst, '\x1b', '[')
	dst = strconv.AppendInt(dst, int64(code), 10)
	if hasShifted {
		dst = append(dst, ':')
		dst = strconv.AppendInt(dst, int64(shifted), 10)
	}
	if mods != 1 || includeEvent || includeText {
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(mods), 10)
		if includeEvent {
			dst = append(dst, ':')
			dst = strconv.AppendInt(dst, int64(eventType), 10)
		}
	}
	if includeText {
		dst = append(dst, ';')
		dst = append(dst, text...)
	}
	return append(dst, 'u')
}

// appendKittyFunctional appends CSI 1;mods[:event] final or
// CSI code;mods[:event] ~, omitting the default modifier.
func appendKittyFunctional(dst []byte, final byte, code int, tilde bool, mods, eventType int, includeEvent bool) []byte {
	dst = append(dst, '\x1b', '[')
	if !tilde {
		if mods == 1 && !includeEvent {
			return append(dst, final)
		}
		dst = append(dst, '1')
	} else {
		dst = strconv.AppendInt(dst, int64(code), 10)
	}
	if mods != 1 || includeEvent {
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(mods), 10)
		if includeEvent {
			dst = append(dst, ':')
			dst = strconv.AppendInt(dst, int64(eventType), 10)
		}
	}
	if tilde {
		return append(dst, '~')
	}
	return append(dst, final)
}

// kittyTextCodepoints formats the text a key inserts as the protocol's
// colon-separated code points, omitting control characters.
func kittyTextCodepoints(text string) string {
	b := make([]byte, 0, len(text)+4)
	first := true
	for _, character := range text {
		if character < 0x20 || character == 0x7f {
			continue
		}
		if !first {
			b = append(b, ':')
		}
		b = strconv.AppendInt(b, int64(character), 10)
		first = false
	}
	return string(b)
}

// encodeModifyOtherKey encodes modified keys according to xterm's
// modifyOtherKeys resource (CSI 27 ; mod ; code ~). Level 1 covers chords that
// have no distinct legacy representation (such as Shift+Enter, Ctrl+Enter and
// Ctrl+punctuation); level 2 covers all modified special and printable keys
// except bare Shift on printable text and Shift+Tab (which stays CSI Z).
func encodeModifyOtherKey(event KeyEvent, level uint8, backspace byte) []byte {
	if event.Key.IsModifier() || event.Modifiers&ModifierMeta != 0 {
		return nil
	}
	shift := event.Modifiers&ModifierShift != 0
	alt := event.Modifiers&ModifierAlt != 0
	control := event.Modifiers&ModifierControl != 0
	if !shift && !alt && !control {
		return nil
	}
	mod := 1
	if shift {
		mod += 1
	}
	if alt {
		mod += 2
	}
	if control {
		mod += 4
	}
	encode := func(code int) []byte {
		b := make([]byte, 0, 16)
		b = append(b, '\x1b', '[', '2', '7', ';')
		b = strconv.AppendInt(b, int64(mod), 10)
		b = append(b, ';')
		b = strconv.AppendInt(b, int64(code), 10)
		return append(b, '~')
	}

	// Linux delivers Space as the named KeySpace, while Windows and macOS
	// deliver Shift+Space on the raw character path as KeyUnknown with " ".
	// Normalize both event forms so Space chords encode identically everywhere.
	key := event.Key
	if key == KeyUnknown && (event.Text == " " || (event.Text == "" && event.Typed == " ")) {
		key = KeySpace
	}

	switch key {
	case KeyEnter:
		if level >= 2 || shift || control {
			return encode(13)
		}
		return nil
	case KeyTab:
		if shift && !alt && !control {
			return nil // Shift+Tab keeps legacy CSI Z (backtab)
		}
		if level >= 2 || control {
			return encode(9)
		}
		return nil
	case KeyEscape:
		if level >= 2 || shift || control {
			return encode(27)
		}
		return nil
	case KeyBackspace:
		code := int(DeleteByte)
		if backspace != 0 {
			code = int(backspace)
		}
		if level >= 2 || shift {
			return encode(code)
		}
		return nil
	case KeySpace:
		if level >= 2 || shift {
			return encode(' ')
		}
		return nil
	case KeyUnknown:
		// Bare Shift on printable text produces the shifted character itself.
		if !control && !alt {
			return nil
		}
		r, ok := modifyOtherKeysRune(event, shift)
		if !ok {
			return nil
		}
		if level >= 2 {
			return encode(int(r))
		}
		// Level 1: encode Control chords that have no legacy C0 byte, and
		// Control+Shift on letters (which otherwise collapse to Control+letter).
		// Standard C0 chords such as Ctrl+a, Ctrl+_ (undo) and Ctrl+^ stay
		// legacy when the fallback encoder actually produces a C0 byte.
		if control {
			if shift && r >= 'A' && r <= 'Z' {
				return encode(int(r))
			}
			if textRune, ok := singlePrintableRune(keyTextForEncoding(event)); ok {
				if _, legacy := controlCode(textRune); legacy {
					return nil
				}
			}
			return encode(int(r))
		}
		return nil
	default:
		return nil
	}
}

// keyTextForEncoding is the character whose control code a Control+Shift chord
// sends: the layout's typed character when the platform reports it, otherwise
// the unshifted Text mapped through the US-layout fallback. The returned text
// is never shifted a second time.
func keyTextForEncoding(event KeyEvent) string {
	if event.Key == KeyUnknown && event.Modifiers&(ModifierControl|ModifierShift) == ModifierControl|ModifierShift {
		if typed, ok := singlePrintableRune(event.Typed); ok {
			// Typed is only the layout's character when the control table knows
			// it. Shifted punctuation such as "{" or a non-Latin letter has no
			// control code: keep the base Text below, as before this fallback
			// existed, instead of dropping the key.
			if _, known := controlCode(typed); known {
				return event.Typed
			}
		}
		if character, ok := singlePrintableRune(event.Text); ok {
			return string(controlCharacter(character, true))
		}
	}
	return event.Text
}

func singlePrintableRune(s string) (rune, bool) {
	if s == "" {
		return 0, false
	}
	r, size := utf8.DecodeRuneInString(s)
	if size != len(s) || (r == utf8.RuneError && size == 1) || r < 0x20 || r == 0x7f {
		return 0, false
	}
	return r, true
}

func modifyOtherKeysRune(event KeyEvent, shift bool) (rune, bool) {
	if shift && event.Typed != "" {
		if r, ok := singlePrintableRune(event.Typed); ok {
			return r, true
		}
	}
	r, ok := singlePrintableRune(event.Text)
	if !ok {
		return 0, false
	}
	if shift && r >= 'a' && r <= 'z' {
		r -= 'a' - 'A'
	}
	return r, true
}
