package term

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Modes are the terminal modes an application can switch. The owner reads
// them to decide how to encode keys and how to present the screen.
type Modes struct {
	AppCursorKeys   bool // DECCKM: arrows send SS3 instead of CSI
	AppKeypad       bool // DECKPAM
	BracketedPaste  bool // 2004
	FocusReporting  bool // 1004
	AlternateScroll bool // 1007
	ReverseVideo    bool // DECSCNM
	CursorVisible   bool // DECTCEM
	AltScreen       bool
	Origin          bool // DECOM
	Autowrap        bool // DECAWM
	Insert          bool // IRM
	Newline         bool // LNM
	Sync            bool // DECSET 2026 synchronized update
	Win32Input      bool // DECSET 9001
}

type parseState uint8

const (
	stGround parseState = iota
	stEscape
	stEscOne
	stCSI
	stOSC
	stOSCEsc
	stIgnore
	stIgnoreEsc
)

func (t *Terminal) consume(b byte) {
	if b == 0x18 || b == 0x1a { // CAN / SUB abort any sequence
		t.pstate = stGround
		t.csiBuf = t.csiBuf[:0]
		t.oscBuf = t.oscBuf[:0]
		t.u8n = 0
		return
	}
	switch t.pstate {
	case stGround:
		t.groundByte(b)
	case stEscape:
		t.escapeByte(b)
	case stEscOne:
		if t.escByte == '#' && b == '8' {
			t.decaln()
		}
		t.pstate = stGround
	case stCSI:
		t.csiByte(b)
	case stOSC:
		switch b {
		case '\a':
			t.handleOSC(t.oscBuf)
			t.pstate = stGround
		case 0x1b:
			t.pstate = stOSCEsc
		default:
			if len(t.oscBuf) < 4096 {
				t.oscBuf = append(t.oscBuf, b)
			}
		}
	case stOSCEsc:
		if b == '\\' {
			t.handleOSC(t.oscBuf)
			t.pstate = stGround
		} else {
			t.pstate = stGround
			t.consume(b)
		}
	case stIgnore:
		if b == 0x1b {
			t.pstate = stIgnoreEsc
		}
	case stIgnoreEsc:
		if b == '\\' {
			t.pstate = stGround
		} else {
			t.pstate = stIgnore
		}
	}
}

func (t *Terminal) groundByte(b byte) {
	switch b {
	case 0x1b:
		t.pstate = stEscape
		t.escByte = 0
		t.csiBuf = t.csiBuf[:0]
		t.csiPref = 0
		t.u8n = 0
	case '\a':
		if t.bell != nil {
			t.bell()
		}
	case '\b':
		t.cursor.pending = false
		if t.cursor.x > 0 {
			t.cursor.x--
		}
	case '\t':
		t.tab()
	case '\n', '\v', '\f':
		t.lineFeed()
		if t.modes.Newline {
			t.cursor.x = 0
		}
	case '\r':
		t.cursor.x = 0
		t.cursor.pending = false
	case 0x0e, 0x0f: // SO / SI charset shifts: ignored
	case 0x7f:
		// DEL is ignored.
	default:
		if b < 0x20 {
			return
		}
		if b < 0x80 {
			t.putRune(rune(b))
			return
		}
		t.feedUTF8(b)
	}
}

func (t *Terminal) feedUTF8(b byte) {
	if t.u8n == 0 {
		if b >= 0xc2 && b <= 0xf4 {
			t.u8Buf[0] = b
			t.u8n = 1
		}
		return
	}
	if b < 0x80 || b > 0xbf {
		t.u8n = 0
		t.groundByte(b)
		return
	}
	t.u8Buf[t.u8n] = b
	t.u8n++
	if t.u8n >= 2 && utf8.FullRune(t.u8Buf[:t.u8n]) {
		r, _ := utf8.DecodeRune(t.u8Buf[:t.u8n])
		t.u8n = 0
		if r != utf8.RuneError {
			t.putRune(r)
		}
	} else if t.u8n == len(t.u8Buf) {
		t.u8n = 0
	}
}

func (t *Terminal) escapeByte(b byte) {
	switch b {
	case '[':
		t.pstate = stCSI
		t.csiBuf = t.csiBuf[:0]
		t.csiPref = 0
	case ']':
		t.pstate = stOSC
		t.oscBuf = t.oscBuf[:0]
	case 'P', 'X', '^', '_':
		t.pstate = stIgnore
	case '(', ')', '*', '+', '#', '%':
		t.escByte = b
		t.pstate = stEscOne
	case '7':
		t.saveCursor()
		t.pstate = stGround
	case '8':
		t.restoreCursor()
		t.pstate = stGround
	case 'D':
		t.lineFeed()
		t.pstate = stGround
	case 'E':
		t.cursor.x = 0
		t.lineFeed()
		t.pstate = stGround
	case 'M':
		t.reverseIndex()
		t.pstate = stGround
	case 'c':
		t.Reset()
	case '=':
		t.modes.AppKeypad = true
		t.pstate = stGround
	case '>':
		t.modes.AppKeypad = false
		t.pstate = stGround
	case 'H':
		if t.cursor.x >= 0 && t.cursor.x < len(t.tabs) {
			t.tabs[t.cursor.x] = true
		}
		t.pstate = stGround
	case '\\':
		t.pstate = stGround
	default:
		t.pstate = stGround
	}
}

func (t *Terminal) csiByte(b byte) {
	switch {
	case b >= 0x30 && b <= 0x3f:
		if len(t.csiBuf) == 0 && (b == '?' || b == '>' || b == '<' || b == '=' || b == '!') {
			t.csiPref = b
			return
		}
		if len(t.csiBuf) < 256 {
			t.csiBuf = append(t.csiBuf, b)
		}
	case b >= 0x20 && b <= 0x2f:
		// Intermediate bytes (for example DECSCUSR's space) do not change
		// the parameter list we act on.
	case b >= 0x40 && b <= 0x7e:
		t.dispatchCSI(t.csiPref, t.csiBuf, b)
		t.pstate = stGround
		t.csiBuf = t.csiBuf[:0]
		t.csiPref = 0
	case b == 0x1b:
		t.pstate = stEscape
		t.escByte = 0
		t.csiBuf = t.csiBuf[:0]
		t.csiPref = 0
	default:
		t.pstate = stGround
	}
}

func (t *Terminal) decaln() {
	for y := range t.screen {
		row := &t.screen[y]
		for x := range row.Cells {
			row.Cells[x] = Cell{R: 'E', FG: t.style.fg, BG: t.style.bg, Attr: t.style.attr &^ (WideHead | WideTail)}
		}
		row.Wrapped = false
		row.Version++
	}
	t.cursor.x = 0
	t.cursor.y = 0
	t.cursor.pending = false
	t.scrollTop = 0
	t.scrollBottom = t.rows - 1
	t.version++
}

func parseCSISegments(raw []byte) [][]int {
	if len(raw) == 0 {
		return nil
	}
	parts := strings.Split(string(raw), ";")
	out := make([][]int, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			out = append(out, []int{0})
			continue
		}
		subs := strings.Split(part, ":")
		vals := make([]int, 0, len(subs))
		for _, sub := range subs {
			if sub == "" {
				vals = append(vals, 0)
				continue
			}
			n, err := strconv.Atoi(sub)
			if err != nil || n < 0 {
				n = 0
			}
			vals = append(vals, n)
		}
		out = append(out, vals)
	}
	return out
}

func paramDefault(segs [][]int, i, def int) int {
	if i >= len(segs) || len(segs[i]) == 0 {
		return def
	}
	v := segs[i][0]
	if v == 0 {
		return def
	}
	return v
}

func paramValue(segs [][]int, i, def int) int {
	if i >= len(segs) || len(segs[i]) == 0 {
		return def
	}
	return segs[i][0]
}

func (t *Terminal) dispatchCSI(prefix byte, raw []byte, final byte) {
	segs := parseCSISegments(raw)
	switch prefix {
	case '?':
		switch final {
		case 'h':
			t.setPrivateModes(segs, true)
		case 'l':
			t.setPrivateModes(segs, false)
		case 'n':
			if paramValue(segs, 0, 0) == 6 {
				t.sendReply([]byte("\x1b[?" + strconv.Itoa(t.cursor.y+1) + ";" + strconv.Itoa(t.cursor.x+1) + "R"))
			}
		case 'J':
			t.eraseDisplay(paramValue(segs, 0, 0))
		case 'K':
			t.eraseLine(paramValue(segs, 0, 0))
		}
		return
	case '>':
		switch final {
		case 'c':
			t.sendReply([]byte("\x1b[>0;100;0c"))
		case 'm':
			if len(segs) > 0 && segs[0][0] == 4 {
				if len(segs) > 1 {
					mode := segs[1][0]
					if mode > 2 {
						mode = 2
					}
					t.modifyOtherKeys = uint8(mode)
				} else {
					t.modifyOtherKeys = 1
				}
			}
		case 'u':
			t.kittyStack = append(t.kittyStack, t.kittyFlags)
			if len(segs) > 0 {
				t.kittyFlags = uint32(segs[0][0])
			}
		}
		return
	case '<':
		if final == 'u' && len(t.kittyStack) > 0 {
			t.kittyFlags = t.kittyStack[len(t.kittyStack)-1]
			t.kittyStack = t.kittyStack[:len(t.kittyStack)-1]
		} else if final == 'u' {
			t.kittyFlags = 0
		}
		return
	case '=':
		if final == 'u' && len(segs) > 0 {
			t.kittyFlags = uint32(segs[0][0])
		}
		return
	case '!':
		if final == 'p' {
			t.softReset()
		}
		return
	}

	switch final {
	case 'm':
		t.applySGR(segs)
	case 'A':
		t.moveVertical(-paramDefault(segs, 0, 1))
	case 'B':
		t.moveVertical(paramDefault(segs, 0, 1))
	case 'C':
		t.cursor.pending = false
		t.cursor.x = clampInt(t.cursor.x+paramDefault(segs, 0, 1), 0, t.cols-1)
	case 'D':
		t.cursor.pending = false
		t.cursor.x = clampInt(t.cursor.x-paramDefault(segs, 0, 1), 0, t.cols-1)
	case 'E':
		t.cursor.x = 0
		t.moveVertical(paramDefault(segs, 0, 1))
	case 'F':
		t.cursor.x = 0
		t.moveVertical(-paramDefault(segs, 0, 1))
	case 'G', '`':
		t.cursor.pending = false
		t.cursor.x = clampInt(paramDefault(segs, 0, 1)-1, 0, t.cols-1)
	case 'd':
		t.cursor.pending = false
		t.cursor.y = clampInt(paramDefault(segs, 0, 1)-1, 0, t.rows-1)
	case 'H', 'f':
		row := paramDefault(segs, 0, 1)
		col := paramDefault(segs, 1, 1)
		y := row - 1
		if t.modes.Origin {
			y += t.scrollTop
		}
		t.cursor.y = clampInt(y, 0, t.rows-1)
		t.cursor.x = clampInt(col-1, 0, t.cols-1)
		t.cursor.pending = false
	case 'J':
		t.eraseDisplay(paramValue(segs, 0, 0))
	case 'K':
		t.eraseLine(paramValue(segs, 0, 0))
	case 'X':
		n := paramDefault(segs, 0, 1)
		t.eraseRange(t.cursor.y, t.cursor.x, t.cursor.x+n)
	case '@':
		t.insertCells(paramDefault(segs, 0, 1))
	case 'P':
		t.deleteCells(paramDefault(segs, 0, 1))
	case 'L':
		t.insertLines(paramDefault(segs, 0, 1))
	case 'M':
		t.deleteLines(paramDefault(segs, 0, 1))
	case 'S':
		t.scrollUp(paramDefault(segs, 0, 1), t.scrollTop, t.scrollBottom)
	case 'T':
		t.scrollDown(paramDefault(segs, 0, 1), t.scrollTop, t.scrollBottom)
	case 'r':
		top := paramDefault(segs, 0, 1) - 1
		bottom := paramDefault(segs, 1, t.rows) - 1
		if top >= 0 && bottom < t.rows && top < bottom {
			t.scrollTop = top
			t.scrollBottom = bottom
			t.cursor.x = 0
			if t.modes.Origin {
				t.cursor.y = t.scrollTop
			} else {
				t.cursor.y = 0
			}
			t.cursor.pending = false
		}
	case 's':
		t.saveCursor()
	case 'u':
		t.restoreCursor()
	case 'h':
		t.setAnsiModes(segs, true)
	case 'l':
		t.setAnsiModes(segs, false)
	case 'n':
		switch paramValue(segs, 0, 0) {
		case 5:
			t.sendReply([]byte("\x1b[0n"))
		case 6:
			t.sendReply([]byte("\x1b[" + strconv.Itoa(t.cursor.y+1) + ";" + strconv.Itoa(t.cursor.x+1) + "R"))
		}
	case 'c':
		t.sendReply([]byte("\x1b[?1;2c"))
	case 'g':
		switch paramValue(segs, 0, 0) {
		case 0:
			for i := range t.tabs {
				t.tabs[i] = false
			}
		case 3:
			if t.cursor.x >= 0 && t.cursor.x < len(t.tabs) {
				t.tabs[t.cursor.x] = false
			}
		}
	case 'b':
		if t.hasLastRune {
			n := paramDefault(segs, 0, 1)
			for i := 0; i < n && i < t.cols*t.rows; i++ {
				t.putRune(t.lastRune)
			}
		}
	case 'q':
		style := paramValue(segs, 0, 0)
		switch style {
		case 0, 1:
			t.cursorStyle, t.cursorSteady = CursorBlock, false
		case 2:
			t.cursorStyle, t.cursorSteady = CursorBlock, true
		case 3:
			t.cursorStyle, t.cursorSteady = CursorUnderline, false
		case 4:
			t.cursorStyle, t.cursorSteady = CursorUnderline, true
		case 5:
			t.cursorStyle, t.cursorSteady = CursorBar, false
		case 6:
			t.cursorStyle, t.cursorSteady = CursorBar, true
		}
	case 't':
		t.windowOp(segs)
	}
}

func (t *Terminal) moveVertical(delta int) {
	minY, maxY := 0, t.rows-1
	if t.cursor.y >= t.scrollTop && t.cursor.y <= t.scrollBottom {
		minY, maxY = t.scrollTop, t.scrollBottom
	}
	t.cursor.y = clampInt(t.cursor.y+delta, minY, maxY)
	t.cursor.pending = false
}

func (t *Terminal) windowOp(segs [][]int) {
	switch paramValue(segs, 0, 0) {
	case 18:
		t.sendReply([]byte("\x1b[8;" + strconv.Itoa(t.rows) + ";" + strconv.Itoa(t.cols) + "t"))
	case 21:
		t.sendReply([]byte("\x1b]l" + t.title + "\x1b\\"))
	case 22:
		t.titleStack = append(t.titleStack, t.title)
		if len(t.titleStack) > 32 {
			t.titleStack = t.titleStack[1:]
		}
	case 23:
		if len(t.titleStack) > 0 {
			t.title = t.titleStack[len(t.titleStack)-1]
			t.titleStack = t.titleStack[:len(t.titleStack)-1]
			t.version++
		}
	}
}

func (t *Terminal) applySGR(segs [][]int) {
	if len(segs) == 0 {
		segs = [][]int{{0}}
	}
	for i := 0; i < len(segs); i++ {
		s := segs[i]
		if len(s) == 0 {
			continue
		}
		p := s[0]
		switch {
		case p == 0:
			t.style = style{}
		case p == 1:
			t.style.attr |= Bold
		case p == 2:
			t.style.attr |= Dim
		case p == 3:
			t.style.attr |= Italic
		case p == 4:
			t.style.attr |= Underline
		case p == 5, p == 6:
			t.style.attr |= Blink
		case p == 7:
			t.style.attr |= Inverse
		case p == 8:
			t.style.attr |= Hidden
		case p == 9:
			t.style.attr |= Strikethrough
		case p == 21:
			t.style.attr |= Underline
		case p == 22:
			t.style.attr &^= Bold | Dim
		case p == 23:
			t.style.attr &^= Italic
		case p == 24:
			t.style.attr &^= Underline
		case p == 25:
			t.style.attr &^= Blink
		case p == 27:
			t.style.attr &^= Inverse
		case p == 28:
			t.style.attr &^= Hidden
		case p == 29:
			t.style.attr &^= Strikethrough
		case p >= 30 && p <= 37:
			t.style.fg = Indexed(uint8(p - 30))
		case p == 39:
			t.style.fg = 0
		case p >= 40 && p <= 47:
			t.style.bg = Indexed(uint8(p - 40))
		case p == 49:
			t.style.bg = 0
		case p >= 90 && p <= 97:
			t.style.fg = Indexed(uint8(p - 90 + 8))
		case p >= 100 && p <= 107:
			t.style.bg = Indexed(uint8(p - 100 + 8))
		case p == 38 || p == 48:
			if c, ok, consumed := extendedColor(s, segs, i); ok {
				if p == 38 {
					t.style.fg = c
				} else {
					t.style.bg = c
				}
				i += consumed
			}
		}
	}
}

// extendedColor parses both the semicolon form (38;5;n, 38;2;r;g;b) and the
// colon form (38:5:n, 38:2:r:g:b). consumed counts extra semicolon segments.
func extendedColor(s []int, segs [][]int, i int) (Color, bool, int) {
	if len(s) > 1 {
		kind := s[1]
		if kind == 5 && len(s) > 2 {
			return Indexed(uint8(s[2])), true, 0
		}
		if kind == 2 {
			var r, g, b int
			if len(s) >= 6 {
				r, g, b = s[3], s[4], s[5]
			} else if len(s) >= 5 {
				r, g, b = s[2], s[3], s[4]
			} else {
				return 0, false, 0
			}
			return RGB(uint8(r), uint8(g), uint8(b)), true, 0
		}
		return 0, false, 0
	}
	if i+1 >= len(segs) {
		return 0, false, 0
	}
	kind := segs[i+1][0]
	if kind == 5 && i+2 < len(segs) {
		return Indexed(uint8(segs[i+2][0])), true, 2
	}
	if kind == 2 && i+4 < len(segs) {
		r, g, b := segs[i+2][0], segs[i+3][0], segs[i+4][0]
		return RGB(uint8(r), uint8(g), uint8(b)), true, 4
	}
	return 0, false, 0
}

func (t *Terminal) handleOSC(buf []byte) {
	payload := string(buf)
	idx := strings.IndexByte(payload, ';')
	if idx < 0 {
		return
	}
	code := payload[:idx]
	rest := payload[idx+1:]
	switch code {
	case "0", "2":
		clean := sanitizeTitle(rest)
		if len(clean) > 1024 {
			clean = clean[:1024]
		}
		if clean != t.title {
			t.title = clean
			t.version++
		}
	case "22":
		// OSC 2 sets the window title even when preceded by other numbers.
	}
}

func sanitizeTitle(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
