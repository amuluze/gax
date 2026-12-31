package term

import "testing"

func TestEncodeClassicKeys(t *testing.T) {
	bs := byte(0x7f)
	cases := []struct {
		name string
		ev   KeyEvent
		app  bool
		want string
	}{
		{"enter", KeyEvent{Key: KeyEnter}, false, "\r"},
		{"tab", KeyEvent{Key: KeyTab}, false, "\t"},
		{"shift-tab", KeyEvent{Key: KeyTab, Modifiers: ModifierShift}, false, "\x1b[Z"},
		{"backspace", KeyEvent{Key: KeyBackspace}, false, "\x7f"},
		{"ctrl-backspace", KeyEvent{Key: KeyBackspace, Modifiers: ModifierControl}, false, "\b"},
		{"escape", KeyEvent{Key: KeyEscape}, false, "\x1b"},
		{"space", KeyEvent{Key: KeySpace}, false, " "},
		{"up", KeyEvent{Key: KeyUp}, false, "\x1b[A"},
		{"up app", KeyEvent{Key: KeyUp}, true, "\x1bOA"},
		{"up mods", KeyEvent{Key: KeyUp, Modifiers: ModifierShift | ModifierAlt}, false, "\x1b[1;4A"},
		{"home app", KeyEvent{Key: KeyHome}, true, "\x1bOH"},
		{"insert", KeyEvent{Key: KeyInsert}, false, "\x1b[2~"},
		{"delete mod", KeyEvent{Key: KeyDelete, Modifiers: ModifierControl}, false, "\x1b[3;5~"},
		{"pgup", KeyEvent{Key: KeyPageUp}, false, "\x1b[5~"},
		{"pgdn", KeyEvent{Key: KeyPageDown}, false, "\x1b[6~"},
		{"f1", KeyEvent{Key: KeyF1}, false, "\x1bOP"},
		{"f4 shifted", KeyEvent{Key: KeyF4, Modifiers: ModifierShift}, false, "\x1b[1;2S"},
		{"f5", KeyEvent{Key: KeyF5}, false, "\x1b[15~"},
		{"f12 ctrl", KeyEvent{Key: KeyF12, Modifiers: ModifierControl}, false, "\x1b[24;5~"},
		{"text a", KeyEvent{Text: "a"}, false, "a"},
		{"typed cjk", KeyEvent{Typed: "中"}, false, "中"},
		{"ctrl c", KeyEvent{Text: "c", Modifiers: ModifierControl}, false, "\x03"},
		{"ctrl d", KeyEvent{Text: "d", Modifiers: ModifierControl}, false, "\x04"},
		{"alt x", KeyEvent{Text: "x", Modifiers: ModifierAlt}, false, "\x1bx"},
		{"ctrl-alt x", KeyEvent{Text: "x", Modifiers: ModifierControl | ModifierAlt}, false, "\x1b\x18"},
		{"modifier only", KeyEvent{Key: KeyShiftLeft}, false, ""},
		{"release ignored", KeyEvent{Key: KeyUp, Release: true}, false, ""},
	}
	for _, tc := range cases {
		got := EncodeKeyEvent(tc.ev, 0, tc.app, bs)
		if string(got) != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := EncodeKey(KeyLeft, ModifierAlt|ModifierShift, "", false, bs); string(got) != "\x1b[1;4D" {
		t.Fatalf("EncodeKey = %q", got)
	}
	if got := EncodeKey(KeyBackspace, 0, "", false, 0x08); string(got) != "\x08" {
		t.Fatalf("custom backspace = %q", got)
	}
}

func TestEncodeKittyKeyboardProtocol(t *testing.T) {
	bs := byte(0x7f)
	if got := EncodeKeyEvent(KeyEvent{Text: "a"}, 1, false, bs); string(got) != "a" {
		t.Fatalf("flags=1 plain text should stay text: %q", got)
	}
	if got := EncodeKeyEvent(KeyEvent{Text: "a"}, 8, false, bs); string(got) != "\x1b[97u" {
		t.Fatalf("flags=8 report all = %q", got)
	}
	if got := EncodeKeyEvent(KeyEvent{Text: "c", Modifiers: ModifierControl}, 1, false, bs); string(got) != "\x1b[99;5u" {
		t.Fatalf("kitty ctrl-c = %q", got)
	}
	if got := EncodeKeyEvent(KeyEvent{Key: KeyUp, Modifiers: ModifierShift}, 1, true, bs); string(got) != "\x1b[57419;2u" {
		t.Fatalf("kitty shift-up = %q", got)
	}
	if got := EncodeKeyEvent(KeyEvent{Key: KeyUp, Release: true}, 2, false, bs); string(got) != "\x1b[57419;1:3u" {
		t.Fatalf("kitty release = %q", got)
	}
	if got := EncodeKeyEvent(KeyEvent{Key: KeyUp, Repeat: true}, 2, false, bs); string(got) != "\x1b[57419;1:2u" {
		t.Fatalf("kitty repeat = %q", got)
	}
}

func TestEncodeModifyOtherKeys(t *testing.T) {
	bs := byte(0x7f)
	if got := EncodeKeyEventWithModifyOtherKeys(KeyEvent{Text: "a", Modifiers: ModifierControl}, 0, 1, false, bs); string(got) != "\x1b[27;5;97~" {
		t.Fatalf("modifyOtherKeys mode1 ctrl-a = %q", got)
	}
	if got := EncodeKeyEventWithModifyOtherKeys(KeyEvent{Text: "a"}, 0, 1, false, bs); string(got) != "a" {
		t.Fatalf("mode1 plain a = %q", got)
	}
	if got := EncodeKeyEventWithModifyOtherKeys(KeyEvent{Text: "a"}, 0, 2, false, bs); string(got) != "\x1b[27;1;97~" {
		t.Fatalf("mode2 plain a = %q", got)
	}
	if got := EncodeKeyEventWithModifyOtherKeys(KeyEvent{Text: "c", Modifiers: ModifierControl}, 1, 2, false, bs); string(got) != "\x1b[99;5u" {
		t.Fatalf("kitty flags should take precedence: %q", got)
	}
}

func TestEncodePasteAndCommandLineEdit(t *testing.T) {
	if got := EncodePaste("hi\n", false); string(got) != "hi\n" {
		t.Fatalf("plain paste = %q", got)
	}
	if got := EncodePaste("hi", true); string(got) != "\x1b[200~hi\x1b[201~" {
		t.Fatalf("bracketed paste = %q", got)
	}
	if edit, ok := CommandLineEdit(KeyLeft, ModifierAlt); !ok || edit != "backward-word" {
		t.Fatalf("alt-left edit = %q %v", edit, ok)
	}
	if _, ok := CommandLineEdit(KeyEnter, 0); ok {
		t.Fatalf("enter should not be an edit command")
	}
}
