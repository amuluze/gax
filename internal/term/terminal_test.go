package term

import (
	"strconv"
	"strings"
	"testing"
)

func newTestTerm(cols, rows, scrollback int) *Terminal {
	t := New(cols, rows, scrollback)
	t.SetReply(func([]byte) {})
	return t
}

func visible(t *Terminal) string {
	return t.Text()
}

func TestNewTerminalDefaults(t *testing.T) {
	term := newTestTerm(20, 4, 100)
	cols, rows := term.Size()
	if cols != 20 || rows != 4 {
		t.Fatalf("size = %dx%d", cols, rows)
	}
	if term.ViewRows() != 4 || term.Scrollback() != 0 || term.ViewOffset() != 0 {
		t.Fatalf("unexpected view state")
	}
	m := term.Modes()
	if !m.CursorVisible || !m.Autowrap {
		t.Fatalf("default modes not set: %+v", m)
	}
	cur := term.Cursor()
	if !cur.Visible || cur.X != 0 || cur.Y != 0 || cur.Style != CursorBlock {
		t.Fatalf("cursor = %+v", cur)
	}
	if term.Version() == 0 {
		t.Fatalf("version not initialized")
	}
	term2 := New(0, 0, 0)
	if c, r := term2.Size(); c != 1 || r != 1 {
		t.Fatalf("zero size not clamped: %dx%d", c, r)
	}
}

func TestPrintCRLFBackspaceTab(t *testing.T) {
	term := newTestTerm(20, 3, 10)
	term.Write([]byte("hello\r\n"))
	if got := term.RowText(0); got != "hello" {
		t.Fatalf("row0 = %q", got)
	}
	if cur := term.Cursor(); cur.X != 0 || cur.Y != 1 {
		t.Fatalf("after CRLF cursor = %+v", cur)
	}
	term.Write([]byte("world\r"))
	if cur := term.Cursor(); cur.X != 0 || cur.Y != 1 {
		t.Fatalf("after CR cursor = %+v", cur)
	}
	term.Write([]byte("X"))
	if got := term.RowText(1); got != "Xorld" {
		t.Fatalf("after CR overwrite = %q", got)
	}
	term.Write([]byte("\b\bZ"))
	if got := term.RowText(1); got != "Zorld" {
		t.Fatalf("after BS + print = %q", got)
	}
	term.Write([]byte("\r\tT"))
	if got := term.RowText(1); got != "Zorld   T" {
		t.Fatalf("after tab = %q", got)
	}
}

func TestAutowrapAndBackspaceAcrossWrap(t *testing.T) {
	term := newTestTerm(5, 3, 10)
	term.Write([]byte("abcde"))
	if cur := term.Cursor(); cur.X != 4 || cur.Y != 0 {
		t.Fatalf("cursor at edge = %+v", cur)
	}
	if term.RowIsWrapped(0) {
		t.Fatalf("row marked wrapped before wrap occurred")
	}
	term.Write([]byte("f"))
	if got := term.RowText(0); got != "abcde" {
		t.Fatalf("row0 = %q", got)
	}
	if got := term.RowText(1); got != "f" {
		t.Fatalf("row1 = %q", got)
	}
	if !term.RowIsWrapped(0) {
		t.Fatalf("row should be marked wrapped")
	}
	// Disabling autowrap overwrites the last column instead of wrapping.
	term.Write([]byte("\x1b[?7l"))
	term.Write([]byte("\rZZZ"))
	if got := term.RowText(1); got != "ZZZ" {
		t.Fatalf("no-autowrap row1 = %q", got)
	}
}

func TestScrollbackAndViewOffset(t *testing.T) {
	term := newTestTerm(10, 3, 2)
	for i := 0; i < 5; i++ {
		term.Write([]byte("line" + strconv.Itoa(i) + "\r\n"))
	}
	if term.Scrollback() != 2 {
		t.Fatalf("scrollback = %d, want 2", term.Scrollback())
	}
	// Rows visible are line3 and line4 on the screen.
	if got := term.RowText(0); got != "line3" {
		t.Fatalf("top visible = %q", got)
	}
	if !term.Scroll(1) || term.ViewOffset() != 1 {
		t.Fatalf("scroll up failed: offset=%d", term.ViewOffset())
	}
	if got := term.RowText(0); got != "line2" {
		t.Fatalf("scrolled row0 = %q", got)
	}
	if !term.Scroll(10) || term.ViewOffset() != 2 {
		t.Fatalf("scroll clamp = %d", term.ViewOffset())
	}
	if term.Scroll(1) {
		t.Fatalf("scroll past oldest should not move")
	}
	if !term.Scroll(-2) || term.ViewOffset() != 0 {
		t.Fatalf("scroll to bottom failed: %d", term.ViewOffset())
	}
	if term.Scroll(-1) {
		t.Fatalf("scroll below bottom should not move")
	}
	term.Scroll(1)
	term.ClearScrollback()
	if term.Scrollback() != 0 || term.ViewOffset() != 0 {
		t.Fatalf("clear scrollback left state: %d/%d", term.Scrollback(), term.ViewOffset())
	}
}

func TestScrollbackUnlimitedAndZero(t *testing.T) {
	unlimited := newTestTerm(5, 2, UnlimitedScrollback)
	for i := 0; i < 30; i++ {
		unlimited.Write([]byte("x\r\n"))
	}
	if unlimited.Scrollback() != 29 {
		t.Fatalf("unlimited scrollback = %d", unlimited.Scrollback())
	}
	none := newTestTerm(5, 2, 0)
	for i := 0; i < 10; i++ {
		none.Write([]byte("y\r\n"))
	}
	if none.Scrollback() != 0 {
		t.Fatalf("zero scrollback retained %d", none.Scrollback())
	}
	unlimited.SetScrollbackLimit(5)
	if unlimited.Scrollback() != 5 {
		t.Fatalf("limit = %d", unlimited.Scrollback())
	}
}

func TestCSICursorMovementAndErase(t *testing.T) {
	term := newTestTerm(10, 5, 10)
	term.Write([]byte("0123456789\r\nabcdefghij\r\nklmnopqrst"))
	term.Write([]byte("\x1b[1;1H"))
	if cur := term.Cursor(); cur.X != 0 || cur.Y != 0 {
		t.Fatalf("CUP -> %+v", cur)
	}
	term.Write([]byte("\x1b[2C\x1b[2B"))
	if cur := term.Cursor(); cur.X != 2 || cur.Y != 2 {
		t.Fatalf("CUF/CUD -> %+v", cur)
	}
	term.Write([]byte("\x1b[0K"))
	if got := term.RowText(2); got != "kl" {
		t.Fatalf("EL0 = %q", got)
	}
	term.Write([]byte("\x1b[2;3H\x1b[2X"))
	if got := term.RowText(1); got != "ab  efghij" {
		t.Fatalf("ECH = %q", got)
	}
	term.Write([]byte("\x1b[1;5H\x1b[2@"))
	if got := term.RowText(0); got != "0123  4567" {
		t.Fatalf("ICH = %q", got)
	}
	term.Write([]byte("\x1b[1;1H\x1b[2P"))
	if got := term.RowText(0); got != "23  4567" {
		t.Fatalf("DCH = %q", got)
	}
	term.Write([]byte("\x1b[1;10H\x1b[1J"))
	if got := term.RowText(0); got != "" {
		t.Fatalf("ED1 row0 = %q", got)
	}
	if got := term.RowText(1); got != "ab  efghij" {
		t.Fatalf("ED1 should keep rows below cursor = %q", got)
	}
	term.Write([]byte("\x1b[2J"))
	for i := 0; i < 5; i++ {
		if got := term.RowText(i); got != "" {
			t.Fatalf("ED2 row%d = %q", i, got)
		}
	}
}

func TestScrollRegionAndInsertDeleteLines(t *testing.T) {
	term := newTestTerm(8, 5, 10)
	for i := 0; i < 5; i++ {
		line := "row" + strconv.Itoa(i)
		if i < 4 {
			line += "\r\n"
		}
		term.Write([]byte(line))
	}
	// Region rows 2..4 (1-based), cursor inside, scroll up two lines.
	term.Write([]byte("\x1b[2;4r\x1b[3;1H\x1b[2S"))
	if got := term.RowText(0); got != "row0" {
		t.Fatalf("row0 changed: %q", got)
	}
	if got := term.RowText(1); got != "row3" {
		t.Fatalf("region top after scroll = %q", got)
	}
	if got := term.RowText(2); got != "" {
		t.Fatalf("region middle after scroll = %q", got)
	}
	if got := term.RowText(3); got != "" {
		t.Fatalf("region bottom after scroll = %q", got)
	}
	// Reset region and test insert/delete lines.
	term.Write([]byte("\x1b[r\x1b[1;1H\x1b[2L"))
	if term.RowText(0) != "" || term.RowText(2) != "row0" {
		t.Fatalf("IL: row0=%q row2=%q", term.RowText(0), term.RowText(2))
	}
	term.Write([]byte("\x1b[1;1H\x1b[2M"))
	if got := term.RowText(0); got != "row0" {
		t.Fatalf("DL: row0=%q", got)
	}
}

func TestScrollRegionClampsVerticalMovement(t *testing.T) {
	term := newTestTerm(8, 5, 10)
	term.Write([]byte("\x1b[2;4r\x1b[3;1H"))
	term.Write([]byte("\x1b[10A"))
	if cur := term.Cursor(); cur.Y != 1 {
		t.Fatalf("CU clamped to region top: %+v", cur)
	}
	term.Write([]byte("\x1b[10B"))
	if cur := term.Cursor(); cur.Y != 3 {
		t.Fatalf("CD clamped to region bottom: %+v", cur)
	}
}

func TestSGRColorsAndAttributes(t *testing.T) {
	term := newTestTerm(30, 2, 10)
	term.Write([]byte("\x1b[1;3;4;7;31mA"))
	term.Write([]byte("\x1b[0mB"))
	term.Write([]byte("\x1b[38;5;200;48;2;1;2;3mC"))
	term.Write([]byte("\x1b[0m\x1b[38:2::9:8:7mD"))
	term.Write([]byte("\x1b[0m\x1b[91mE\x1b[104mF"))
	rows := term.Row(0)
	cellAt := func(x int) Cell { return rows.Cells[x] }
	a := cellAt(0)
	if a.R != 'A' || a.Attr&(Bold|Italic|Underline|Inverse) != Bold|Italic|Underline|Inverse {
		t.Fatalf("A cell = %+v", a)
	}
	if a.FG.Kind() != PaletteColor || a.FG.Index() != 1 {
		t.Fatalf("A fg = %+v", a.FG)
	}
	b := cellAt(1)
	if b.Attr != 0 || b.FG.Kind() != DefaultColor {
		t.Fatalf("B cell = %+v", b)
	}
	c := cellAt(2)
	if c.FG.Kind() != PaletteColor || c.FG.Index() != 200 {
		t.Fatalf("C fg = %+v", c.FG)
	}
	if c.BG.Kind() != TrueColor {
		t.Fatalf("C bg kind = %v", c.BG.Kind())
	}
	if r, g, bl := c.BG.Components(); r != 1 || g != 2 || bl != 3 {
		t.Fatalf("C bg = %d,%d,%d", r, g, bl)
	}
	d := cellAt(3)
	if r, g, bl := d.FG.Components(); d.FG.Kind() != TrueColor || r != 9 || g != 8 || bl != 7 {
		t.Fatalf("D fg = %+v", d.FG)
	}
	e := cellAt(4)
	if e.FG.Kind() != PaletteColor || e.FG.Index() != 9 {
		t.Fatalf("E bright fg = %+v", e.FG)
	}
	f := cellAt(5)
	if f.BG.Kind() != PaletteColor || f.BG.Index() != 12 {
		t.Fatalf("F bright bg = %+v", f.BG)
	}
	if r, g, bl := Resolve(1, nil); r == 0 && g == 0 && bl == 0 {
		t.Fatalf("Resolve(1) should be non-black")
	}
	if r, g, bl := Resolve(196, nil); !(r > 0 && g == 0 && bl == 0) {
		t.Fatalf("Resolve(196) = %d,%d,%d", r, g, bl)
	}
	if r, g, bl := Resolve(232, nil); r != 8 || g != 8 || bl != 8 {
		t.Fatalf("Resolve(232) = %d,%d,%d", r, g, bl)
	}
}

func TestWideCharactersAndWrapping(t *testing.T) {
	term := newTestTerm(6, 3, 10)
	term.Write([]byte("a中b"))
	row := term.Row(0)
	if row.Cells[0].R != 'a' {
		t.Fatalf("cell0 = %+v", row.Cells[0])
	}
	if row.Cells[1].R != '中' || row.Cells[1].Attr&WideHead == 0 {
		t.Fatalf("wide head = %+v", row.Cells[1])
	}
	if row.Cells[2].Attr&WideTail == 0 {
		t.Fatalf("wide tail = %+v", row.Cells[2])
	}
	if row.Cells[3].R != 'b' {
		t.Fatalf("after wide char = %+v", row.Cells[3])
	}
	if cur := term.Cursor(); cur.X != 4 || cur.Y != 0 {
		t.Fatalf("cursor after wide = %+v", cur)
	}
	// A wide char at the last column wraps to the next line.
	term.Write([]byte("\x1b[1;6H中"))
	if got := term.Row(0).Cells[5]; got.R != 0 {
		t.Fatalf("last col should be blank after wrap, got %+v", got)
	}
	if got := term.Row(1).Cells[0]; got.R != '中' || got.Attr&WideHead == 0 {
		t.Fatalf("wrapped wide head = %+v", got)
	}
	// Overwriting the tail clears the head.
	term.Write([]byte("\x1b[1;3HZ"))
	row0 := term.Row(0)
	if row0.Cells[1].R != 0 {
		t.Fatalf("wide head not cleared: %+v", row0.Cells[1])
	}
	if row0.Cells[2].R != 'Z' {
		t.Fatalf("overwrite cell = %+v", row0.Cells[2])
	}
	if Width('中') != 2 || Width('a') != 1 || Width('\u0301') != 0 || Width(0x1f600) != 2 {
		t.Fatalf("Width mismatch")
	}
}

func TestUTF8SplitAcrossWrites(t *testing.T) {
	term := newTestTerm(10, 2, 10)
	bytes := []byte("é中😀")
	for i := 0; i < len(bytes); i++ {
		term.Write(bytes[i : i+1])
	}
	if got := term.RowText(0); got != "é中😀" {
		t.Fatalf("split utf8 = %q", got)
	}
}

func TestOSCTitleAndModes(t *testing.T) {
	term := newTestTerm(10, 3, 10)
	term.Write([]byte("\x1b]0;my title\a"))
	if term.Title() != "my title" {
		t.Fatalf("title = %q", term.Title())
	}
	term.Write([]byte("\x1b]2;second\x1b\\"))
	if term.Title() != "second" {
		t.Fatalf("st title = %q", term.Title())
	}
	term.Write([]byte("\x1b[?1h\x1b[?2004h\x1b[?25l\x1b[?7l"))
	m := term.Modes()
	if !m.AppCursorKeys || !m.BracketedPaste || m.CursorVisible || m.Autowrap {
		t.Fatalf("modes = %+v", m)
	}
	term.Write([]byte("\x1b[?1l\x1b[?2004l\x1b[?25h\x1b[?7h"))
	m = term.Modes()
	if m.AppCursorKeys || m.BracketedPaste || !m.CursorVisible || !m.Autowrap {
		t.Fatalf("modes after reset = %+v", m)
	}
	// Keyboard protocol and modifyOtherKeys sequences.
	term.Write([]byte("\x1b[>5u"))
	if term.KeyboardFlags() != 5 {
		t.Fatalf("kitty flags = %d", term.KeyboardFlags())
	}
	term.Write([]byte("\x1b[<u"))
	if term.KeyboardFlags() != 0 {
		t.Fatalf("kitty pop = %d", term.KeyboardFlags())
	}
	term.Write([]byte("\x1b[>4;2m"))
	if term.ModifyOtherKeys() != 2 {
		t.Fatalf("modifyOtherKeys = %d", term.ModifyOtherKeys())
	}
}

func TestAlternateScreenPreservesMain(t *testing.T) {
	term := newTestTerm(10, 3, 10)
	term.Write([]byte("main"))
	term.Write([]byte("\x1b[?1049h"))
	if !term.Modes().AltScreen {
		t.Fatalf("alt mode not set")
	}
	if got := visible(term); strings.Contains(got, "main") {
		t.Fatalf("alt screen kept main content: %q", got)
	}
	term.Write([]byte("alt"))
	term.Write([]byte("\x1b[?1049l"))
	if term.Modes().AltScreen {
		t.Fatalf("alt mode not cleared")
	}
	if got := term.RowText(0); got != "main" {
		t.Fatalf("main restored = %q", got)
	}
	if cur := term.Cursor(); cur.X != 4 || cur.Y != 0 {
		t.Fatalf("cursor restored = %+v", cur)
	}
}

func TestDSRDAAndWindowReports(t *testing.T) {
	term := newTestTerm(20, 5, 10)
	var got [][]byte
	term.SetReply(func(p []byte) { got = append(got, append([]byte(nil), p...)) })
	term.Write([]byte("abc\x1b[2;4H"))
	term.Write([]byte("\x1b[6n"))
	term.Write([]byte("\x1b[5n"))
	term.Write([]byte("\x1b[c"))
	term.Write([]byte("\x1b[>c"))
	term.Write([]byte("\x1b[18t"))
	if len(got) != 5 {
		t.Fatalf("replies = %d: %q", len(got), got)
	}
	if string(got[0]) != "\x1b[2;4R" {
		t.Fatalf("CPR = %q", got[0])
	}
	if string(got[1]) != "\x1b[0n" {
		t.Fatalf("DSR = %q", got[1])
	}
	if !strings.HasPrefix(string(got[2]), "\x1b[?") || !strings.HasSuffix(string(got[2]), "c") {
		t.Fatalf("DA = %q", got[2])
	}
	if !strings.HasPrefix(string(got[3]), "\x1b[>") || !strings.HasSuffix(string(got[3]), "c") {
		t.Fatalf("secondary DA = %q", got[3])
	}
	if string(got[4]) != "\x1b[8;5;20t" {
		t.Fatalf("window size = %q", got[4])
	}
}

func TestResizeGrowShrinkAndReflowState(t *testing.T) {
	term := newTestTerm(10, 4, 20)
	term.Write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive"))
	// After five lines on a 4-row screen, "one" moved into scrollback.
	if term.Scrollback() != 1 || term.RowText(0) != "two" {
		t.Fatalf("before resize: hist=%d row0=%q", term.Scrollback(), term.RowText(0))
	}
	term.Resize(20, 6)
	cols, rows := term.Size()
	if cols != 20 || rows != 6 {
		t.Fatalf("size after grow = %dx%d", cols, rows)
	}
	if term.RowText(0) != "two" || term.ViewRows() != 6 {
		t.Fatalf("content after grow: %q", term.RowText(0))
	}
	term.Write([]byte("row6\r\nrow7\r\nrow8\r\nrow9"))
	// Shrinking rows while the cursor is on the bottom keeps it visible.
	term.Resize(20, 3)
	if _, rows := term.Size(); rows != 3 {
		t.Fatalf("rows after shrink = %d", rows)
	}
	if cur := term.Cursor(); cur.Y < 0 || cur.Y >= 3 {
		t.Fatalf("cursor outside shrunken screen: %+v", cur)
	}
	// Shrinking columns truncates rows without panicking.
	term.Resize(3, 3)
	for i := 0; i < 3; i++ {
		if len(term.Row(i).Cells) != 3 {
			t.Fatalf("row %d cells = %d", i, len(term.Row(i).Cells))
		}
	}
}

func TestResetClearsEverything(t *testing.T) {
	term := newTestTerm(10, 3, 10)
	term.Write([]byte("abc\r\n\x1b]0;title\a\x1b[1;31mred"))
	term.Scroll(1)
	term.Reset()
	if term.Title() != "" || term.Scrollback() != 0 || term.ViewOffset() != 0 {
		t.Fatalf("reset left state")
	}
	if strings.TrimSpace(visible(term)) != "" {
		t.Fatalf("reset screen = %q", visible(term))
	}
	term.Write([]byte("x"))
	cell := term.Row(0).Cells[0]
	if cell.R != 'x' || cell.Attr != 0 || cell.FG.Kind() != DefaultColor {
		t.Fatalf("style survived reset: %+v", cell)
	}
}

func TestSearchLiteralCaseWholeWordRegexp(t *testing.T) {
	term := newTestTerm(20, 5, 20)
	term.Write([]byte("Hello world\r\nhello there\r\nworldly\r\n"))
	matches, _ := term.Search(nil, "hello", 0)
	if len(matches) != 2 {
		t.Fatalf("case-insensitive matches = %d: %+v", len(matches), matches)
	}
	matches, _ = term.SearchWith(nil, "hello", SearchOptions{MatchCase: true}, 0)
	if len(matches) != 1 || matches[0].Start.Line != 1 {
		t.Fatalf("case-sensitive matches = %+v", matches)
	}
	matches, _ = term.SearchWith(nil, "world", SearchOptions{WholeWord: true}, 0)
	if len(matches) != 1 || matches[0].Start.Line != 0 {
		t.Fatalf("whole word matches = %+v", matches)
	}
	matches, _ = term.SearchWith(nil, `h\w+o`, SearchOptions{Regexp: true}, 0)
	if len(matches) != 2 {
		t.Fatalf("regexp matches = %+v", matches)
	}
	matches, truncated := term.Search(nil, "l", 3)
	if len(matches) != 3 || !truncated {
		t.Fatalf("limit matches = %d truncated=%v", len(matches), truncated)
	}
	if ValidateSearch("", SearchOptions{}) == nil {
		t.Fatalf("empty query should be invalid")
	}
	if ValidateSearch("[", SearchOptions{Regexp: true}) == nil {
		t.Fatalf("bad regexp should be invalid")
	}
}
