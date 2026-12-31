package coding

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

type commandOrigin struct {
	runID     message.RunID
	runSeq    uint64
	pathEpoch uint64
	leaf      message.EntryID
	cwd       string
}

func validateCommandDefs(cmds []extension.Command) (map[string]extension.Command, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	out := make(map[string]extension.Command, len(cmds))
	for _, c := range cmds {
		name := strings.TrimSpace(c.Name)
		if name == "" || name != c.Name || strings.HasPrefix(name, "/") || c.Run == nil {
			return nil, session.ErrConflict
		}
		for _, r := range name {
			if r == '/' || r <= 0x20 || r == 0x7f {
				return nil, session.ErrConflict
			}
		}
		if _, dup := out[name]; dup {
			return nil, session.ErrConflict
		}
		out[name] = c
	}
	return out, nil
}

// lookupCommand checks whether text is a slash input matching a registered command.
// Derived NextPrompt text never calls this function (never recursively parsed).
func (s *Session) lookupCommand(text string) (extension.Command, string, bool) {
	if len(s.commands) == 0 || !strings.HasPrefix(text, "/") {
		return extension.Command{}, "", false
	}
	body := strings.TrimPrefix(text, "/")
	name := body
	args := ""
	for i, r := range body {
		if r == ' ' || r == '\t' || r == '\n' {
			name = body[:i]
			args = strings.TrimSpace(body[i:])
			break
		}
	}
	if name == "" || strings.Contains(name, "/") {
		return extension.Command{}, "", false
	}
	cmd, ok := s.commands[name]
	return cmd, args, ok
}

func (s *Session) submitCommand(ctx context.Context, in session.Input, cmd extension.Command, args string) (session.Receipt, error) {
	if in.ID == "" || !utf8.ValidString(string(in.ID)) || !utf8.ValidString(in.Text) {
		return session.Receipt{}, session.ErrConflict
	}
	if len(in.Files) > 0 {
		for _, b := range in.Files {
			if b.ID == "" || b.Size < 0 || !s.blobVisible(b) {
				return session.Receipt{}, session.ErrConflict
			}
		}
	}
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return session.Receipt{}, ctx.Err()
	case <-s.dispose:
		return session.Receipt{}, session.ErrClosed
	}
	s.gate.Lock()
	if s.Disposed() || ctx.Err() != nil {
		s.gate.Unlock()
		<-s.slots
		if s.Disposed() {
			return session.Receipt{}, session.ErrClosed
		}
		return session.Receipt{}, ctx.Err()
	}
	if old := s.tickets[in.ID]; old != nil {
		s.gate.Unlock()
		<-s.slots
		if !sameInput(in, old.input) {
			return session.Receipt{}, session.ErrConflict
		}
		// Same PromptID while command executing or finished: never run side effect twice.
		return old.wait(ctx, s)
	}
	// K45 / G97: a command evicted from the hot map is answered from the cold
	// index on the caller goroutine, so its side effect never runs twice either.
	if tok, ok := s.cold.known(in.ID); ok {
		s.gate.Unlock()
		<-s.slots
		return s.cold.resolve(ctx, tok, in)
	}
	s.evictTicketsLocked()
	if len(s.tickets) >= maxPromptTickets {
		s.gate.Unlock()
		<-s.slots
		return rejected(in, "queue_full"), nil
	}
	t := &ticket{input: in, bytes: len(in.Text), slotHeld: true, ready: make(chan struct{}), isCommand: true}
	s.tickets[in.ID] = t
	s.gate.Unlock()

	// C only freezes origin and registers worker launch; extension code runs on worker.
	queued := false
	select {
	case s.priority <- func(c *coordinator) {
		c.startCommandExecution(t, cmd, args)
	}:
		queued = true
	case <-s.dispose:
	}
	if !queued {
		s.completeTicketDirect(t, session.Receipt{ID: in.ID, Disposition: session.Handled, Outcome: session.OutcomeFailed, Reason: "session_closed"}, session.ErrClosed)
		return t.wait(ctx, s)
	}
	return t.wait(ctx, s)
}

func (c *coordinator) startCommandExecution(t *ticket, cmd extension.Command, args string) {
	if c.closing || c.s.Disposed() {
		c.complete(t, session.Receipt{ID: t.input.ID, Disposition: session.Handled, Outcome: session.OutcomeFailed, Reason: "session_closed"}, nil)
		return
	}
	origin := commandOrigin{
		runSeq:    c.runSeq,
		pathEpoch: c.stamp.View.PathEpoch,
		leaf:      c.stamp.View.Leaf,
		cwd:       c.meta.CWD,
	}
	if c.active != nil {
		origin.runID = c.active.id
	}
	s := c.s
	go func() {
		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stopBridge := make(chan struct{})
		defer close(stopBridge)
		go func() {
			select {
			case <-s.dispose:
				cancel()
			case <-stopBridge:
			}
		}()
		cc := extension.CommandContext{SessionID: s.id, CWD: origin.cwd, PromptID: t.input.ID}
		res, runErr := runCommandSafe(cctx, cmd, cc, args)
		s.finishCommandOnC(t, origin, res, runErr)
	}()
}

func runCommandSafe(ctx context.Context, cmd extension.Command, cc extension.CommandContext, args string) (res extension.CommandResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = extension.CommandResult{}
			err = errors.New("command panic")
		}
	}()
	return cmd.Run(ctx, cc, args)
}

func (s *Session) finishCommandOnC(t *ticket, origin commandOrigin, res extension.CommandResult, runErr error) {
	select {
	case s.priority <- func(c *coordinator) {
		c.finishCommand(t, origin, res, runErr)
	}:
	case <-s.done:
		s.completeTicketDirect(t, session.Receipt{ID: t.input.ID, Disposition: session.Handled, Outcome: session.OutcomeFailed, Reason: "session_closed"}, session.ErrClosed)
	}
}

func (s *Session) completeTicketDirect(t *ticket, r session.Receipt, err error) {
	t.completeOnce.Do(func() {
		t.completed = true
		t.first = r
		t.current = r
		t.err = err
		close(t.ready)
		s.releaseSlot(t)
	})
}

func (c *coordinator) finishCommand(t *ticket, origin commandOrigin, res extension.CommandResult, runErr error) {
	if c.closing || c.s.Disposed() {
		c.complete(t, session.Receipt{ID: t.input.ID, Disposition: session.Handled, Outcome: session.OutcomeFailed, Reason: "session_closed"}, nil)
		return
	}
	// Local result text is recorded as a non-model note (never enters model history).
	noteText := res.Text
	if noteText == "" && runErr != nil {
		noteText = "命令执行失败"
	}
	if strings.TrimSpace(noteText) != "" {
		item := session.HistoryItem{
			ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf,
			At: c.s.cfg.Now().UTC(), Type: "note", Advance: false, ModelVisible: false,
			Source: "command", Command: strings.TrimSpace(t.input.Text), Summary: noteText,
		}
		c.history = append(c.history, item)
		c.index[item.ID] = len(c.history) - 1
		c.stamp.View.Revision++
		c.historyEvent(&item)
		c.enqueueWrite(&item, func(m *journal.Meta) { m.EntryCount = len(c.history) }, false, func(*coordinator, error) {})
	}

	r := session.Receipt{ID: t.input.ID, Disposition: session.Handled, Outcome: session.OutcomeDelivered}
	if runErr != nil {
		r.Outcome = session.OutcomeFailed
		r.Reason = "command_failed"
		c.complete(t, r, nil)
		return
	}
	if strings.TrimSpace(res.NextPrompt) == "" {
		c.complete(t, r, nil)
		return
	}

	// G82 / K54: only hand off NextPrompt if frozen source still matches exactly.
	validIdle := origin.runID == "" && c.active == nil && c.admission == nil && len(c.pending) == 0 &&
		c.runSeq == origin.runSeq && c.stamp.View.PathEpoch == origin.pathEpoch && c.stamp.View.Leaf == origin.leaf &&
		!c.navInFlight && c.compact == nil
	validActive := origin.runID != "" && c.active != nil && c.active.id == origin.runID && c.active.policy == 0 &&
		!c.active.ending && c.admission == nil && c.stamp.View.PathEpoch == origin.pathEpoch
	originValid := (validIdle || validActive) && !c.closing && !c.s.Disposed()

	if originValid {
		fpID := message.PromptID(c.s.cfg.NewID("prompt"))
		in2 := session.Input{ID: fpID, Route: session.Prompt, Text: res.NextPrompt}
		if validActive {
			in2.Route = session.Steer
			in2.Target = origin.runID
		}
		slotOK := false
		select {
		case c.s.slots <- struct{}{}:
			slotOK = true
		default:
		}
		if slotOK {
			t2 := &ticket{input: in2, bytes: len(in2.Text), slotHeld: true, ready: make(chan struct{})}
			c.s.gate.Lock()
			if len(c.s.tickets) < maxPromptTickets {
				c.s.tickets[in2.ID] = t2
				c.s.gate.Unlock()
				// Direct admit bypasses slash-command parsing so NextPrompt is plain text.
				c.admit(t2)
				r.FollowUp = in2.ID
				c.complete(t, r, nil)
				return
			}
			c.s.gate.Unlock()
			c.s.releaseSlot(t2)
		}
	}

	// Source stale or handoff full: persist once into staged (never inject into successor / wake).
	if !t.derivedStaged {
		t.derivedStaged = true
		si := message.StagedInput{
			InputID: message.InputID(c.s.cfg.NewID("input")), OriginPromptID: t.input.ID,
			Text: res.NextPrompt, Revision: 1,
		}
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.Staged = append(m.Staged, si)
		}, false, func(c *coordinator, err error) {
			if err == nil {
				c.inboxEvent()
			}
		})
		r.Reason = "next_prompt_staged"
	}
	c.complete(t, r, nil)
}
