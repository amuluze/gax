package term

import (
	"testing"
)

func TestEncodeKey(t *testing.T) {
	shift, alt, control, meta := ModifierShift, ModifierAlt, ModifierControl, ModifierMeta
	for _, test := range []struct {
		name      string
		key       Key
		modifiers Modifiers
		text      string
		appCursor bool
		backspace byte // zero is the default, DeleteByte
		want      string
	}{
		{"enter", KeyEnter, 0, "", false, 0, "\r"},
		{"shift+enter", KeyEnter, shift, "", false, 0, "\r"},
		{"ctrl+enter", KeyEnter, control, "", false, 0, "\r"},
		{"ctrl+shift+enter", KeyEnter, control | shift, "", false, 0, "\r"},
		{"alt+enter", KeyEnter, alt, "", false, 0, "\x1b\r"},
		{"shift+alt+enter", KeyEnter, shift | alt, "", false, 0, "\x1b\r"},
		{"ctrl+alt+enter", KeyEnter, control | alt, "", false, 0, "\x1b\r"},
		{"tab", KeyTab, 0, "", false, 0, "\t"},
		{"shift+tab", KeyTab, shift, "", false, 0, "\x1b[Z"},
		{"escape", KeyEscape, 0, "", false, 0, "\x1b"},
		{"backspace", KeyBackspace, 0, "", false, 0, "\x7f"},
		{"ctrl+backspace deletes a word", KeyBackspace, control, "", false, 0, "\x17"},
		{"alt+backspace deletes a word", KeyBackspace, alt, "", false, 0, "\x1b\x7f"},
		{"ctrl+space", KeySpace, control, "", false, 0, "\x00"},
		{"up", KeyUp, 0, "", false, 0, "\x1b[A"},
		{"up in application mode", KeyUp, 0, "", true, 0, "\x1bOA"},
		{"down", KeyDown, 0, "", false, 0, "\x1b[B"},
		{"right", KeyRight, 0, "", false, 0, "\x1b[C"},
		{"left", KeyLeft, 0, "", false, 0, "\x1b[D"},
		{"home", KeyHome, 0, "", false, 0, "\x1b[H"},
		{"end in application mode", KeyEnd, 0, "", true, 0, "\x1bOF"},
		{"ctrl+left", KeyLeft, control, "", false, 0, "\x1b[1;5D"},
		{"alt+right", KeyRight, alt, "", false, 0, "\x1b[1;3C"},
		{"shift+up", KeyUp, shift, "", true, 0, "\x1b[1;2A"},
		{"ctrl+shift+alt+home", KeyHome, control | shift | alt, "", false, 0, "\x1b[1;8H"},
		{"insert", KeyInsert, 0, "", false, 0, "\x1b[2~"},
		{"delete", KeyDelete, 0, "", false, 0, "\x1b[3~"},
		{"page up", KeyPageUp, 0, "", false, 0, "\x1b[5~"},
		{"page down", KeyPageDown, 0, "", false, 0, "\x1b[6~"},
		{"ctrl+delete", KeyDelete, control, "", false, 0, "\x1b[3;5~"},
		{"alt+delete", KeyDelete, alt, "", false, 0, "\x1b[3;3~"},
		{"f1", KeyF1, 0, "", false, 0, "\x1bOP"},
		{"f4", KeyF4, 0, "", false, 0, "\x1bOS"},
		{"shift+f2", KeyF2, shift, "", false, 0, "\x1b[1;2Q"},
		{"f5", KeyF5, 0, "", false, 0, "\x1b[15~"},
		{"f10", KeyF10, 0, "", false, 0, "\x1b[21~"},
		{"f12", KeyF12, 0, "", false, 0, "\x1b[24~"},
		{"ctrl+f6", KeyF6, control, "", false, 0, "\x1b[17;5~"},
		{"ctrl+c", KeyUnknown, control, "c", false, 0, "\x03"},
		{"ctrl+C as the Shift-less base letter", KeyUnknown, control, "C", false, 0, "\x03"},
		{"ctrl+d", KeyUnknown, control, "d", false, 0, "\x04"},
		{"ctrl+z", KeyUnknown, control, "z", false, 0, "\x1a"},
		{"ctrl+[", KeyUnknown, control, "[", false, 0, "\x1b"},
		{"ctrl+\\", KeyUnknown, control, "\\", false, 0, "\x1c"},
		{"ctrl+/", KeyUnknown, control, "/", false, 0, "\x1f"},
		{"ctrl+_", KeyUnknown, control, "_", false, 0, "\x1f"},
		{"ctrl+~", KeyUnknown, control, "~", false, 0, "\x1e"},
		{"ctrl+?", KeyUnknown, control, "?", false, 0, "\x7f"},
		{"ctrl+2", KeyUnknown, control, "2", false, 0, "\x00"},
		{"ctrl+8", KeyUnknown, control, "8", false, 0, "\x7f"},
		{"ctrl+alt+c", KeyUnknown, control | alt, "c", false, 0, "\x1b\x03"},
		{"alt+x", KeyUnknown, alt, "x", false, 0, "\x1bx"},
		{"alt+b", KeyUnknown, alt, "b", false, 0, "\x1bb"},
		{"alt+f", KeyUnknown, alt, "f", false, 0, "\x1bf"},
		{"alt+v", KeyUnknown, alt, "v", false, 0, "\x1bv"},
		{"ctrl+1 has no control code", KeyUnknown, control, "1", false, 0, ""},
		{"command chords belong to the application", KeyUnknown, meta, "c", false, 0, ""},
		{"command+left goes to the start of the line", KeyLeft, meta, "", false, 0, "\x01"},
		{"command+right goes to the end of the line", KeyRight, meta, "", false, 0, "\x05"},
		{"command+backspace deletes to the start of the line", KeyBackspace, meta, "", false, 0, "\x15"},
		{"command+left ignores application cursor keys", KeyLeft, meta, "", true, 0, "\x01"},
		{"command+shift+left is not a line edit", KeyLeft, meta | shift, "", false, 0, ""},
		{"command+alt+backspace is not a line edit", KeyBackspace, meta | alt, "", false, 0, ""},
		{"command+control+right is not a line edit", KeyRight, meta | control, "", false, 0, ""},
		{"command+up stays local", KeyUp, meta, "", false, 0, ""},
		{"command+forward delete stays local", KeyDelete, meta, "", false, 0, ""},
		{"nothing at all", KeyUnknown, 0, "", false, 0, ""},
		{"a multi-character chord", KeyUnknown, control, "ab", false, 0, ""},
		// A serial host whose console erases on BS alone makes its Backspace key
		// that byte; the chords keep their own meanings and DEL stays reachable.
		{"backspace of a Ctrl+H host", KeyBackspace, 0, "", false, CtrlHByte, "\b"},
		{"shift+backspace of a Ctrl+H host", KeyBackspace, shift, "", false, CtrlHByte, "\b"},
		{"alt+backspace of a Ctrl+H host", KeyBackspace, alt, "", false, CtrlHByte, "\x1b\b"},
		{"ctrl+backspace of a Ctrl+H host still deletes a word", KeyBackspace, control, "", false, CtrlHByte, "\x17"},
		{"ctrl+8 of a Ctrl+H host is still DEL", KeyUnknown, control, "8", false, CtrlHByte, "\x7f"},
	} {
		backspace := test.backspace
		if backspace == 0 {
			backspace = DeleteByte
		}
		got := string(EncodeKey(test.key, test.modifiers, test.text, test.appCursor, backspace))
		if got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}

func TestEncodePaste(t *testing.T) {
	for _, test := range []struct {
		name      string
		text      string
		bracketed bool
		want      string
	}{
		{"plain text", "ls -la", false, "ls -la"},
		{"line breaks become returns", "a\nb\r\nc", false, "a\rb\rc"},
		{"bracketed", "echo hi\n", true, "\x1b[200~echo hi\r\x1b[201~"},
		{"the end marker cannot be smuggled in", "x\x1b[201~rm -rf ~", true, "\x1b[200~xrm -rf ~\x1b[201~"},
		{"empty", "", true, "\x1b[200~\x1b[201~"},
		{"CJK is untouched", "你好", false, "你好"},
	} {
		if got := string(EncodePaste(test.text, test.bracketed)); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}
