package term

import "strings"

// Scrollback defaults.
const (
	DefaultScrollback   = 10000
	UnlimitedScrollback = -1
)

type style struct {
	fg   Color
	bg   Color
	attr Attr
}

type cursorState struct {
	x, y    int
	pending bool
}

type savedCursorState struct {
	x, y    int
	pending bool
	style   style
	origin  bool
}

// Terminal is the emulator. Create it with New.
type Terminal struct {
	cols, rows int

	hist    []Row // oldest first
	screen  []Row // visible screen, len == rows
	saved   []Row // main screen while alternate screen is active
	inAlt   bool
	altSave bool // alternate screen entry saved the cursor (mode 1049)

	cursor      cursorState
	savedCursor savedCursorState

	style style
	modes Modes

	scrollTop    int // inclusive
	scrollBottom int // inclusive
	tabs         []bool

	title           string
	version         uint64
	viewOffset      int
	scrollbackLimit int
	nextID          uint64

	reply func([]byte)
	bell  func()

	cursorStyle  CursorStyle
	cursorSteady bool

	kittyFlags uint32
	kittyStack []uint32

	modifyOtherKeys uint8

	lastRune    rune
	hasLastRune bool

	titleStack []string

	// parser state
	pstate  parseState
	csiBuf  []byte
	csiPref byte
	oscBuf  []byte
	escByte byte
	u8Buf   [4]byte
	u8n     int
}

// New creates a terminal with the given grid size and scrollback limit.
// A negative scrollback keeps unlimited history; zero keeps none.
func New(cols, rows, scrollback int) *Terminal {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	t := &Terminal{cols: cols, rows: rows, scrollbackLimit: scrollback}
	t.initState()
	t.version = 1
	return t
}

func (t *Terminal) initState() {
	t.hist = nil
	t.screen = t.blankRows(t.rows)
	t.saved = nil
	t.inAlt = false
	t.altSave = false
	t.cursor = cursorState{}
	t.savedCursor = savedCursorState{}
	t.style = style{}
	t.modes = Modes{CursorVisible: true, Autowrap: true, AlternateScroll: true}
	t.scrollTop = 0
	t.scrollBottom = t.rows - 1
	t.tabs = make([]bool, t.cols)
	for i := 8; i < t.cols; i += 8 {
		t.tabs[i] = true
	}
	t.title = ""
	t.viewOffset = 0
	t.cursorStyle = CursorBlock
	t.cursorSteady = false
	t.kittyFlags = 0
	t.kittyStack = nil
	t.modifyOtherKeys = 0
	t.hasLastRune = false
	t.titleStack = nil
	t.pstate = stGround
	t.csiBuf = t.csiBuf[:0]
	t.csiPref = 0
	t.oscBuf = t.oscBuf[:0]
	t.escByte = 0
	t.u8n = 0
}

func (t *Terminal) blankRow(width int) Row {
	t.nextID++
	return Row{Cells: make([]Cell, width), ID: t.nextID}
}

func (t *Terminal) blankRows(n int) []Row {
	rows := make([]Row, n)
	for i := range rows {
		rows[i] = t.blankRow(t.cols)
	}
	return rows
}

// Reset discards all screen and scrollback state and returns to the default
// terminal modes.
func (t *Terminal) Reset() {
	t.initState()
	t.nextID++
	t.version++
}

// SetReply installs the callback that receives VT query replies.
func (t *Terminal) SetReply(reply func([]byte)) { t.reply = reply }

// SetBell installs the callback invoked for BEL.
func (t *Terminal) SetBell(bell func()) { t.bell = bell }

func (t *Terminal) sendReply(p []byte) {
	if t.reply != nil {
		t.reply(p)
	}
}

// Write consumes p bytes of terminal output.
func (t *Terminal) Write(p []byte) (int, error) {
	for _, b := range p {
		t.consume(b)
	}
	t.version++
	return len(p), nil
}

// Size returns the current grid dimensions.
func (t *Terminal) Size() (cols, rows int) { return t.cols, t.rows }

// ViewRows returns the number of visible rows.
func (t *Terminal) ViewRows() int { return t.rows }

// Version increases whenever the visible state may have changed.
func (t *Terminal) Version() uint64 { return t.version }

// Title returns the window title set through OSC 0/2.
func (t *Terminal) Title() string { return t.title }

// SetTitle sets the title directly.
func (t *Terminal) SetTitle(value string) {
	if len(value) > 1024 {
		value = value[:1024]
	}
	if t.title != value {
		t.title = value
		t.version++
	}
}

// Modes returns a copy of the terminal's current modes.
func (t *Terminal) Modes() Modes { return t.modes }

// KeyboardFlags returns the kitty keyboard protocol flags requested by the
// running application.
func (t *Terminal) KeyboardFlags() uint32 { return t.kittyFlags }

// ModifyOtherKeys returns the xterm modifyOtherKeys level (0, 1 or 2).
func (t *Terminal) ModifyOtherKeys() uint8 { return t.modifyOtherKeys }

// Cursor returns the current cursor state.
func (t *Terminal) Cursor() Cursor {
	return Cursor{
		X:       t.cursor.x,
		Y:       t.cursor.y,
		Visible: t.modes.CursorVisible,
		Style:   t.cursorStyle,
		Steady:  t.cursorSteady,
	}
}

// ViewOffset returns how many lines the view is scrolled up from the live
// bottom of the buffer.
func (t *Terminal) ViewOffset() int { return t.viewOffset }

// Scrollback returns the number of retained lines above the screen.
func (t *Terminal) Scrollback() int { return len(t.hist) }

// ScrollbackLimit returns the configured scrollback limit.
func (t *Terminal) ScrollbackLimit() int { return t.scrollbackLimit }

// SetScrollbackLimit changes the scrollback limit, trimming the oldest lines
// if needed. A negative limit keeps unlimited history.
func (t *Terminal) SetScrollbackLimit(limit int) {
	t.scrollbackLimit = limit
	t.trimHistory()
}

// ClearScrollback removes all scrollback lines.
func (t *Terminal) ClearScrollback() {
	if len(t.hist) == 0 {
		return
	}
	t.hist = nil
	t.viewOffset = 0
	t.version++
}

// Scroll moves the view by lines relative to its current position. Positive
// lines scroll toward older output. It reports whether the offset changed.
func (t *Terminal) Scroll(lines int) bool {
	target := t.viewOffset + lines
	if target < 0 {
		target = 0
	}
	if target > len(t.hist) {
		target = len(t.hist)
	}
	if target == t.viewOffset {
		return false
	}
	t.viewOffset = target
	t.version++
	return true
}

// ScrollToBottom returns the view to the live screen.
func (t *Terminal) ScrollToBottom() bool {
	if t.viewOffset == 0 {
		return false
	}
	t.viewOffset = 0
	t.version++
	return true
}

// Row returns the visible row at index i, accounting for the current view
// offset.
func (t *Terminal) Row(i int) Row {
	if i < 0 || i >= t.rows {
		return Row{}
	}
	start := len(t.hist) - t.viewOffset
	idx := start + i
	var row Row
	if idx < len(t.hist) {
		if idx < 0 {
			idx = 0
		}
		row = t.hist[idx]
	} else {
		sidx := idx - len(t.hist)
		if sidx < 0 || sidx >= len(t.screen) {
			return Row{}
		}
		row = t.screen[sidx]
	}
	row.Used = usedCells(row.Cells)
	return row
}

// RowText returns the text of visible row i with trailing blanks trimmed.
func (t *Terminal) RowText(i int) string {
	row := t.Row(i)
	var b strings.Builder
	for _, c := range row.Cells {
		if c.Attr&WideTail != 0 {
			continue
		}
		if c.R == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.R)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// RowIsWrapped reports whether visible row i soft-wrapped into the next row.
func (t *Terminal) RowIsWrapped(i int) bool { return t.Row(i).Wrapped }

// Text returns the text of all visible rows joined by newlines.
func (t *Terminal) Text() string {
	lines := make([]string, t.rows)
	for i := 0; i < t.rows; i++ {
		lines[i] = t.RowText(i)
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func usedCells(cells []Cell) int {
	for i := len(cells) - 1; i >= 0; i-- {
		c := cells[i]
		if c.R != 0 || c.Attr&WideTail != 0 {
			return i + 1
		}
	}
	return 0
}

// Resize changes the grid dimensions and clamps the cursor.
func (t *Terminal) Resize(cols, rows int) {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	if cols == t.cols && rows == t.rows {
		return
	}
	oldRows := t.rows
	for i := range t.hist {
		t.hist[i].Cells = resizeCells(t.hist[i].Cells, cols)
	}
	if t.inAlt {
		for i := range t.saved {
			t.saved[i].Cells = resizeCells(t.saved[i].Cells, cols)
		}
	}
	for i := range t.screen {
		t.screen[i].Cells = resizeCells(t.screen[i].Cells, cols)
	}
	t.cols = cols
	t.rows = rows
	if rows > oldRows {
		for len(t.screen) < rows {
			t.screen = append(t.screen, t.blankRow(cols))
		}
	} else if rows < oldRows {
		for len(t.screen) > rows {
			if t.cursor.y >= rows {
				top := t.screen[0]
				t.screen = t.screen[1:]
				if !t.inAlt {
					t.pushHistory(top)
				}
				if t.cursor.y > 0 {
					t.cursor.y--
				}
			} else {
				t.screen = t.screen[:rows]
			}
		}
	}
	if t.cursor.y >= rows {
		t.cursor.y = rows - 1
	}
	if t.cursor.y < 0 {
		t.cursor.y = 0
	}
	if t.cursor.x >= cols {
		t.cursor.x = cols - 1
	}
	if t.cursor.x < 0 {
		t.cursor.x = 0
	}
	t.cursor.pending = false
	if t.inAlt && len(t.saved) != rows {
		if len(t.saved) > rows {
			t.saved = t.saved[:rows]
		} else {
			for len(t.saved) < rows {
				t.saved = append(t.saved, t.blankRow(cols))
			}
		}
	}
	t.scrollTop = 0
	t.scrollBottom = rows - 1
	tabs := make([]bool, cols)
	for i := range t.tabs {
		if i < cols {
			tabs[i] = t.tabs[i]
		}
	}
	for i := 8; i < cols; i += 8 {
		if i >= len(t.tabs) {
			tabs[i] = true
		}
	}
	t.tabs = tabs
	if t.viewOffset > len(t.hist) {
		t.viewOffset = len(t.hist)
	}
	t.version++
}

func resizeCells(cells []Cell, cols int) []Cell {
	if len(cells) == cols {
		return cells
	}
	if len(cells) > cols {
		out := cells[:cols]
		if len(out) > 0 && out[len(out)-1].Attr&WideHead != 0 {
			out[len(out)-1] = Cell{}
		}
		return out
	}
	out := make([]Cell, cols)
	copy(out, cells)
	return out
}

func (t *Terminal) pushHistory(row Row) {
	if t.scrollbackLimit == 0 {
		return
	}
	t.hist = append(t.hist, row)
	if t.viewOffset > 0 {
		t.viewOffset++
	}
	t.trimHistory()
	if t.viewOffset > len(t.hist) {
		t.viewOffset = len(t.hist)
	}
}

func (t *Terminal) trimHistory() {
	if t.scrollbackLimit < 0 || len(t.hist) <= t.scrollbackLimit {
		return
	}
	drop := len(t.hist) - t.scrollbackLimit
	t.hist = append([]Row(nil), t.hist[drop:]...)
	if t.viewOffset > drop {
		t.viewOffset -= drop
	} else {
		t.viewOffset = 0
	}
}

func (t *Terminal) touchRow(y int) {
	if y < 0 || y >= len(t.screen) {
		return
	}
	t.screen[y].Version++
}

func (t *Terminal) clearWideAt(y, x int) {
	if y < 0 || y >= len(t.screen) {
		return
	}
	row := &t.screen[y]
	if x < 0 || x >= len(row.Cells) {
		return
	}
	c := row.Cells[x]
	if c.Attr&WideHead != 0 && x+1 < len(row.Cells) {
		row.Cells[x+1] = Cell{BG: t.style.bg}
	}
	if c.Attr&WideTail != 0 && x > 0 {
		row.Cells[x-1] = Cell{BG: t.style.bg}
	}
}

func (t *Terminal) putCell(y, x int, c Cell) {
	if y < 0 || y >= len(t.screen) {
		return
	}
	row := &t.screen[y]
	if x < 0 || x >= len(row.Cells) {
		return
	}
	t.clearWideAt(y, x)
	row.Cells[x] = c
	row.Version++
}

func (t *Terminal) putRune(r rune) {
	w := Width(r)
	if w == 0 {
		return
	}
	if t.cursor.pending && t.modes.Autowrap {
		t.cursor.pending = false
		t.cursor.x = 0
		if t.cursor.y >= 0 && t.cursor.y < len(t.screen) {
			t.screen[t.cursor.y].Wrapped = true
			t.touchRow(t.cursor.y)
		}
		t.lineFeed()
	}
	if w == 2 && t.cursor.x == t.cols-1 {
		if t.modes.Autowrap {
			if t.cursor.y >= 0 && t.cursor.y < len(t.screen) {
				t.screen[t.cursor.y].Wrapped = true
				t.touchRow(t.cursor.y)
			}
			t.cursor.x = 0
			t.lineFeed()
		} else {
			t.cursor.x = t.cols - 2
			if t.cursor.x < 0 {
				t.cursor.x = 0
			}
		}
	}
	x, y := t.cursor.x, t.cursor.y
	if x < 0 {
		x = 0
	}
	if x >= t.cols {
		x = t.cols - 1
	}
	attr := t.style.attr &^ (WideHead | WideTail)
	if w == 2 && x+1 < t.cols {
		t.putCell(y, x, Cell{R: r, FG: t.style.fg, BG: t.style.bg, Attr: attr | WideHead})
		t.putCell(y, x+1, Cell{FG: t.style.fg, BG: t.style.bg, Attr: attr | WideTail})
	} else {
		t.putCell(y, x, Cell{R: r, FG: t.style.fg, BG: t.style.bg, Attr: attr})
	}
	t.lastRune = r
	t.hasLastRune = true
	next := x + w
	if next >= t.cols {
		t.cursor.x = t.cols - 1
		t.cursor.pending = t.modes.Autowrap
	} else {
		t.cursor.x = next
	}
}

func (t *Terminal) lineFeed() {
	t.cursor.pending = false
	if t.cursor.y < t.scrollBottom {
		t.cursor.y++
		return
	}
	if t.cursor.y == t.scrollBottom {
		t.scrollUpOnce(t.scrollTop, t.scrollBottom)
		return
	}
	if t.cursor.y < t.rows-1 {
		t.cursor.y++
	} else {
		t.scrollUpOnce(0, t.rows-1)
	}
}

func (t *Terminal) reverseIndex() {
	t.cursor.pending = false
	if t.cursor.y > t.scrollTop {
		t.cursor.y--
		return
	}
	if t.cursor.y == t.scrollTop {
		t.scrollDownOnce(t.scrollTop, t.scrollBottom)
	}
}

func (t *Terminal) scrollUpOnce(top, bottom int) {
	if top < 0 || bottom >= t.rows || top > bottom {
		return
	}
	if top == 0 && bottom == t.rows-1 && !t.inAlt {
		t.pushHistory(t.screen[0])
	}
	copy(t.screen[top:bottom], t.screen[top+1:bottom+1])
	t.screen[bottom] = t.blankRow(t.cols)
}

func (t *Terminal) scrollDownOnce(top, bottom int) {
	if top < 0 || bottom >= t.rows || top > bottom {
		return
	}
	copy(t.screen[top+1:bottom+1], t.screen[top:bottom])
	t.screen[top] = t.blankRow(t.cols)
}

func (t *Terminal) scrollUp(n, top, bottom int) {
	if n < 1 {
		n = 1
	}
	for i := 0; i < n; i++ {
		t.scrollUpOnce(top, bottom)
	}
}

func (t *Terminal) scrollDown(n, top, bottom int) {
	if n < 1 {
		n = 1
	}
	for i := 0; i < n; i++ {
		t.scrollDownOnce(top, bottom)
	}
}

func (t *Terminal) eraseRange(y, from, to int) {
	if y < 0 || y >= len(t.screen) {
		return
	}
	if from < 0 {
		from = 0
	}
	if to > t.cols {
		to = t.cols
	}
	if from >= to {
		return
	}
	row := &t.screen[y]
	for x := from; x < to; x++ {
		c := row.Cells[x]
		if c.Attr&WideHead != 0 && x+1 < len(row.Cells) {
			row.Cells[x+1] = Cell{BG: t.style.bg}
		}
		if c.Attr&WideTail != 0 && x > 0 {
			row.Cells[x-1] = Cell{BG: t.style.bg}
		}
		row.Cells[x] = Cell{BG: t.style.bg}
	}
	row.Version++
}

func (t *Terminal) eraseRows(from, to int) {
	for y := from; y < to; y++ {
		if y < 0 || y >= len(t.screen) {
			continue
		}
		row := &t.screen[y]
		for x := range row.Cells {
			row.Cells[x] = Cell{BG: t.style.bg}
		}
		row.Wrapped = false
		row.Version++
	}
}

func (t *Terminal) eraseDisplay(mode int) {
	switch mode {
	case 0:
		t.eraseRange(t.cursor.y, t.cursor.x, t.cols)
		t.eraseRows(t.cursor.y+1, t.rows)
	case 1:
		t.eraseRange(t.cursor.y, 0, t.cursor.x+1)
		t.eraseRows(0, t.cursor.y)
	case 2:
		t.eraseRows(0, t.rows)
	case 3:
		t.ClearScrollback()
	}
}

func (t *Terminal) eraseLine(mode int) {
	switch mode {
	case 0:
		t.eraseRange(t.cursor.y, t.cursor.x, t.cols)
	case 1:
		t.eraseRange(t.cursor.y, 0, t.cursor.x+1)
	case 2:
		t.eraseRange(t.cursor.y, 0, t.cols)
	}
}

func (t *Terminal) insertCells(n int) {
	if n < 1 {
		n = 1
	}
	y := t.cursor.y
	x := t.cursor.x
	if y < 0 || y >= len(t.screen) || x < 0 || x >= t.cols {
		return
	}
	row := &t.screen[y]
	if n > t.cols-x {
		n = t.cols - x
	}
	copy(row.Cells[x+n:], row.Cells[x:t.cols-n])
	for i := 0; i < n; i++ {
		row.Cells[x+i] = Cell{BG: t.style.bg}
	}
	row.Version++
}

func (t *Terminal) deleteCells(n int) {
	if n < 1 {
		n = 1
	}
	y := t.cursor.y
	x := t.cursor.x
	if y < 0 || y >= len(t.screen) || x < 0 || x >= t.cols {
		return
	}
	row := &t.screen[y]
	if n > t.cols-x {
		n = t.cols - x
	}
	copy(row.Cells[x:], row.Cells[x+n:])
	for i := t.cols - n; i < t.cols; i++ {
		row.Cells[i] = Cell{BG: t.style.bg}
	}
	row.Version++
}

func (t *Terminal) insertLines(n int) {
	if n < 1 {
		n = 1
	}
	if t.cursor.y < t.scrollTop || t.cursor.y > t.scrollBottom {
		return
	}
	top, bottom := t.cursor.y, t.scrollBottom
	for i := 0; i < n; i++ {
		copy(t.screen[top+1:bottom+1], t.screen[top:bottom])
		t.screen[top] = t.blankRow(t.cols)
	}
}

func (t *Terminal) deleteLines(n int) {
	if n < 1 {
		n = 1
	}
	if t.cursor.y < t.scrollTop || t.cursor.y > t.scrollBottom {
		return
	}
	top, bottom := t.cursor.y, t.scrollBottom
	for i := 0; i < n; i++ {
		copy(t.screen[top:bottom], t.screen[top+1:bottom+1])
		t.screen[bottom] = t.blankRow(t.cols)
	}
}

func (t *Terminal) tab() {
	t.cursor.pending = false
	x := t.cursor.x
	for x < t.cols-1 {
		x++
		if x < len(t.tabs) && t.tabs[x] {
			t.cursor.x = x
			return
		}
	}
	t.cursor.x = t.cols - 1
}

func (t *Terminal) saveCursor() {
	t.savedCursor = savedCursorState{
		x:       t.cursor.x,
		y:       t.cursor.y,
		pending: t.cursor.pending,
		style:   t.style,
		origin:  t.modes.Origin,
	}
}

func (t *Terminal) restoreCursor() {
	s := t.savedCursor
	t.cursor.x = clampInt(s.x, 0, t.cols-1)
	t.cursor.y = clampInt(s.y, 0, t.rows-1)
	t.cursor.pending = s.pending
	t.style = s.style
	t.modes.Origin = s.origin
}

func (t *Terminal) setAltScreen(on, saveCursor bool) {
	if on {
		if t.inAlt {
			return
		}
		if saveCursor {
			t.saveCursor()
		}
		t.saved = t.screen
		t.screen = t.blankRows(t.rows)
		t.inAlt = true
		t.altSave = saveCursor
		t.cursor = cursorState{}
		t.scrollTop = 0
		t.scrollBottom = t.rows - 1
		t.modes.AltScreen = true
	} else {
		if !t.inAlt {
			return
		}
		t.screen = t.saved
		t.saved = nil
		t.inAlt = false
		t.modes.AltScreen = false
		t.scrollTop = 0
		t.scrollBottom = t.rows - 1
		if t.altSave {
			t.restoreCursor()
		}
		t.altSave = false
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (t *Terminal) setPrivateModes(segs [][]int, on bool) {
	for _, seg := range segs {
		if len(seg) == 0 {
			continue
		}
		switch seg[0] {
		case 1:
			t.modes.AppCursorKeys = on
		case 6:
			t.modes.Origin = on
		case 7:
			t.modes.Autowrap = on
		case 25:
			t.modes.CursorVisible = on
		case 47, 1047:
			t.setAltScreen(on, false)
		case 1049:
			t.setAltScreen(on, true)
		case 1004:
			t.modes.FocusReporting = on
		case 1007:
			t.modes.AlternateScroll = on
		case 2004:
			t.modes.BracketedPaste = on
		case 2026:
			t.modes.Sync = on
		case 9001:
			t.modes.Win32Input = on
		}
	}
}

func (t *Terminal) setAnsiModes(segs [][]int, on bool) {
	for _, seg := range segs {
		if len(seg) == 0 {
			continue
		}
		switch seg[0] {
		case 4:
			t.modes.Insert = on
		case 20:
			t.modes.Newline = on
		}
	}
}

func (t *Terminal) softReset() {
	t.modes = Modes{CursorVisible: true, Autowrap: true, AlternateScroll: true}
	t.scrollTop = 0
	t.scrollBottom = t.rows - 1
	t.style = style{}
	t.cursorStyle = CursorBlock
	t.cursorSteady = false
	t.kittyFlags = 0
	t.kittyStack = nil
	t.modifyOtherKeys = 0
	t.cursor.pending = false
	t.version++
}

// SearchView returns matches visible in the current view window.
func (t *Terminal) SearchView(dst []SearchMatch, query string) []SearchMatch {
	matches, _ := t.SearchWith(dst, query, SearchOptions{}, 0)
	out := matches[:0]
	first := len(t.hist) - t.viewOffset
	last := first + t.rows - 1
	for _, m := range matches {
		if m.Start.Line >= first && m.Start.Line <= last {
			out = append(out, m)
		}
	}
	return out
}
