package ui

import "github.com/amuluze/kite/ui/terminal"

// ptyDriver routes kite/ui/terminal input into the workspace PTY session. The
// view calls every method on the UI thread. Write errors are dropped: the
// session only receives input while railScreen reports Ended() == false, and
// the exit snapshot closes the rail.
type ptyDriver struct{ rail *TerminalRail }

func (d ptyDriver) WriteKey(ev terminal.KeyEvent) { _ = d.rail.sess.WriteKey(toTermKeyEvent(ev)) }
func (d ptyDriver) WriteText(text string)         { _ = d.rail.sess.CommitText(text) }
func (d ptyDriver) Paste(text string)             { _ = d.rail.sess.PasteText(text) }
func (d ptyDriver) SetPreedit(text string)        { d.rail.sess.SetMarked(text) }

// Resize applies the requested grid at once so the footer and the next paint
// reflect it instead of waiting for the next PTY notification.
func (d ptyDriver) Resize(cols, rows int) {
	s := d.rail.sess
	s.Resize(cols, rows)
	d.rail.applyTermSnapshotOnUI(s.Snapshot())
}
