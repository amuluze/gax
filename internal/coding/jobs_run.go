package coding

import (
	"context"
	"slices"
	"strconv"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/jobs"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (c *coordinator) initJobTracking(cfg Config, entries []history.Entry, manifest journal.Manifest) {
	c.richEntries = make(map[message.EntryID]history.Entry)
	c.jobResultNotes = make(map[message.JobID]message.EntryID)
	c.lateEvidenceIDs = make(map[string]message.EntryID)
	for _, e := range entries {
		switch e.Type {
		case "note":
			if e.Source == "job_result" && e.JobID != "" {
				c.jobResultNotes[e.JobID] = e.ID
			}
			if e.Source == "late_evidence" && e.Evidence != nil {
				c.lateEvidenceIDs[e.Evidence.ID] = e.ID
			}
		}
		if e.Job != nil || e.Evidence != nil || e.WriteIntent != nil {
			c.richEntries[e.ID] = e
		}
	}
	sums, cleanClaims := reconstructJobSummaries(entries, manifest, cfg.Now().UTC(), c.s.id)
	c.s.initJobsWithList(cfg, sums)
	_ = cleanClaims
}

func (s *Session) initJobsWithList(cfg Config, sums []jobs.Summary) {
	if cfg.Jobs != nil {
		s.jobsSvc = cfg.Jobs
	} else {
		s.jobsSvc = jobs.NewManager(jobs.Config{
			MaxPerSession: 4, MaxPerRuntime: 32, Now: cfg.Now,
			Hooks: jobs.Hooks{
				SyncRecord:    s.syncJobRecordFromManager,
				PublishOutput: s.publishOutputBlob,
				OnChange:      s.jobSummaryChanged,
				OnTerminal:    s.jobTerminalRecorded,
				OnSaveError:   s.jobSaveError,
			},
		})
	}
	if len(sums) > 0 {
		s.jobsSvc.RestoreSession(s.id, sums)
	}
}

func cleanManifestOrphanClaims(ctx context.Context, ms journal.MetaStore, sid message.SessionID, ids []message.JobID) error {
	if len(ids) == 0 {
		return nil
	}
	remove := make(map[message.JobID]bool, len(ids))
	for _, id := range ids {
		remove[id] = true
	}
	m, err := ms.LoadManifest(ctx, sid)
	if err != nil {
		return err
	}
	filtered := m.Claims[:0]
	changed := false
	for _, cl := range m.Claims {
		if remove[cl.JobID] {
			changed = true
			continue
		}
		filtered = append(filtered, cl)
	}
	if !changed {
		return nil
	}
	m.Claims = filtered
	_, err = ms.SaveManifest(ctx, m.Revision, m)
	return err
}

func (c *coordinator) onCurrentPath(id message.EntryID) bool {
	if id == "" {
		return true
	}
	leaf := c.stamp.View.Leaf
	for steps := 0; leaf != "" && steps <= len(c.history); steps++ {
		if leaf == id {
			return true
		}
		idx, ok := c.index[leaf]
		if !ok {
			return false
		}
		leaf = c.history[idx].ParentID
	}
	return false
}

func (c *coordinator) hasUnresolvedJobs() bool {
	if c.s.jobsSvc == nil {
		return false
	}
	for _, j := range c.s.jobsSvc.List(c.s.id) {
		if j.NeedsReview || j.State == jobs.StateUnknown {
			return true
		}
	}
	return false
}

func (c *coordinator) jobDeliverable(sum jobs.Summary) bool {
	if sum.Service || sum.NeedsReview || sum.State == jobs.StateUnknown || sum.State == jobs.StateResolved {
		return false
	}
	r := c.active
	if r == nil || r.policy != 0 || r.ending || c.s.Disposed() || c.s.opts.ReadOnly {
		return false
	}
	if sum.OriginRun == "" || sum.OriginRun != r.id {
		return false
	}
	return c.onCurrentPath(sum.OriginLeaf)
}

func jobSummaryIsActive(j jobs.Summary) bool {
	return j.State == jobs.StateStarting || j.State == jobs.StateRunning
}

func jobSummaryIsTerminal(j jobs.Summary) bool {
	switch j.State {
	case jobs.StateCompleted, jobs.StateFailed, jobs.StateCanceled:
		return true
	}
	return false
}

// handleJobTerminal runs on C when jobs.Manager reports a durably recorded exit.
func (c *coordinator) handleJobTerminal(sum jobs.Summary) {
	if sum.ID == "" || c.s.opts.ReadOnly {
		return
	}
	if _, exists := c.jobResultNotes[sum.ID]; exists {
		return
	}
	for _, q := range c.deferredJobTerms {
		if q.ID == sum.ID {
			return
		}
	}
	deliverable := c.jobDeliverable(sum)
	if deliverable && c.active.toolRunning {
		c.deferredJobTerms = append(c.deferredJobTerms, sum)
		return
	}
	c.writeJobNoteNow(sum, deliverable)
}

func jobBodyText(s *Session, sum jobs.Summary) string {
	var out jobs.Output
	if s.jobsSvc != nil {
		out, _ = s.jobsSvc.ReadOutput(s.id, sum.ID, 0, 4096)
	}
	exit := "unknown"
	if sum.ExitCode != nil {
		exit = strconv.Itoa(*sum.ExitCode)
	}
	body := "命令：" + sum.Command + "；状态：" + string(sum.State) + "，退出码：" + exit
	if out.Text != "" {
		body += "\n输出：\n" + out.Text
	}
	if out.Truncated && out.FullRef != nil {
		body += "\n（输出已截断，完整内容见 Blob " + out.FullRef.ID + "）"
	}
	return body
}

func (c *coordinator) writeJobNoteNow(sum jobs.Summary, deliverable bool) {
	body := jobBodyText(c.s, sum)
	if c.jobResultNotes == nil {
		c.jobResultNotes = make(map[message.JobID]message.EntryID)
	}
	id := message.EntryID(c.s.cfg.NewID("entry"))
	item := session.HistoryItem{
		ID: id, Advance: deliverable, Type: "note", Source: "job_result", ModelVisible: deliverable,
		JobID: sum.ID, ExitCode: copyInt(sum.ExitCode), Summary: body, At: c.s.cfg.Now().UTC(),
	}
	if deliverable {
		item.ParentID = c.stamp.View.Leaf
		c.stamp.View.Leaf = id
	} else {
		item.ParentID = sum.OriginLeaf
	}
	c.jobResultNotes[sum.ID] = id // reserve while write is in flight
	c.history = append(c.history, item)
	c.index[id] = len(c.history) - 1
	c.stamp.View.Revision++
	c.historyEvent(&item)
	mutate := func(m *journal.Meta) {
		m.EntryCount = len(c.history)
		if deliverable {
			m.Leaf = id
		}
	}
	c.enqueueWrite(&item, mutate, true, func(c *coordinator, err error) {
		if err != nil {
			delete(c.jobResultNotes, sum.ID)
			return
		}
		if deliverable {
			r := c.active
			if r == nil || r.id != sum.OriginRun || r.policy != 0 || r.ending {
				return
			}
			c.pendingJobNotes = appendUniqueEntryID(c.pendingJobNotes, id)
			c.publish(session.EventView, session.ViewEvent{Reason: "job_result"})
			if c.state == session.StateWaiting || (!r.loopRunning && c.state == session.StateRunning) {
				c.wakeWaiting(r)
			}
		}
	})
}

func appendUniqueEntryID(list []message.EntryID, id message.EntryID) []message.EntryID {
	for _, v := range list {
		if v == id {
			return list
		}
	}
	return append(list, id)
}

func (c *coordinator) unconsumedJobNotesOnPath() []message.EntryID {
	out := make([]message.EntryID, 0, len(c.pendingJobNotes))
	for _, id := range c.pendingJobNotes {
		if c.onCurrentPath(id) {
			out = append(out, id)
		}
	}
	return out
}

func removeEntryIDs(list []message.EntryID, remove []message.EntryID) []message.EntryID {
	if len(remove) == 0 {
		return list
	}
	drop := make(map[message.EntryID]bool, len(remove))
	for _, id := range remove {
		drop[id] = true
	}
	kept := list[:0]
	for _, id := range list {
		if !drop[id] {
			kept = append(kept, id)
		}
	}
	return kept
}

// flushDeferredJobNotes writes deliverable job notes deferred while tool slots
// were active; returns true if at least one note was queued.
func (c *coordinator) flushDeferredJobNotes() bool {
	if len(c.deferredJobTerms) == 0 {
		return false
	}
	q := c.deferredJobTerms
	c.deferredJobTerms = nil
	queued := false
	for _, sum := range q {
		if _, ok := c.jobResultNotes[sum.ID]; ok {
			continue
		}
		c.writeJobNoteNow(sum, c.jobDeliverable(sum))
		queued = true
	}
	return queued
}

func (c *coordinator) runHasUnrecordedJobResults(r *run) (queued bool) {
	if c.s.jobsSvc == nil {
		return false
	}
	for _, sum := range c.s.jobsSvc.List(c.s.id) {
		if sum.Service || sum.OriginRun != r.id || !jobSummaryIsTerminal(sum) {
			continue
		}
		if _, ok := c.jobResultNotes[sum.ID]; ok {
			continue
		}
		c.writeJobNoteNow(sum, c.jobDeliverable(sum))
		queued = true
	}
	return queued
}

func (c *coordinator) runHasActiveFiniteJobs(r *run) bool {
	if c.s.jobsSvc == nil {
		return false
	}
	for _, sum := range c.s.jobsSvc.List(c.s.id) {
		if sum.Service || sum.OriginRun != r.id {
			continue
		}
		if jobSummaryIsActive(sum) {
			return true
		}
	}
	return false
}

// decideAfterAssistantEnd handles StopEnd after assistant durability. It never
// finishes while deliverable/unconsumed job notes remain and yields to waiting
// when finite jobs of this Run are still running.
func (c *coordinator) decideAfterAssistantEnd(r *run, followUp bool) {
	if c.active != r {
		return
	}
	if r.policy != 0 || c.s.Disposed() || c.saveErr != nil {
		why := ""
		if c.saveErr != nil {
			why = "save_failed"
		}
		c.directLoop(r, loopExit)
		c.endRun(r, false, why)
		return
	}
	if c.flushDeferredJobNotes() || c.runHasUnrecordedJobResults(r) {
		c.drainWrites(func() { c.decideAfterAssistantEnd(r, followUp) })
		return
	}
	if c.maybeRunPendingCompact(r, func(c *coordinator) { c.decideAfterAssistantEnd(r, followUp) }) {
		return
	}
	if len(c.pendingJobNotes) > 0 {
		r.followUpModel = true
		c.directLoop(r, loopContinue)
		return
	}
	if len(c.pending) > 0 {
		c.directLoop(r, loopContinue)
		return
	}
	if c.runHasActiveFiniteJobs(r) {
		r.yieldWaiting = true
		r.followUpModel = false
		c.directLoop(r, loopExit)
		return
	}
	if followUp {
		r.turnTicket = nil
		r.followUpModel = true
		c.directLoop(r, loopContinue)
		return
	}
	c.directLoop(r, loopExit)
	c.endRun(r, true, "completed")
}

func (c *coordinator) enterWaiting(r *run) {
	if c.active != r || r.policy != 0 || r.ending || c.s.Disposed() {
		return
	}
	r.yieldWaiting = false
	c.state = session.StateWaiting
	c.publish(session.EventRun, session.RunEvent{State: c.state})
	if len(c.pendingJobNotes) > 0 || len(c.pending) > 0 {
		c.wakeWaiting(r)
	}
}

func (c *coordinator) wakeWaiting(r *run) {
	if c.active != r || r.loopRunning || r.policy != 0 || r.ending || c.s.Disposed() {
		return
	}
	r.yieldWaiting = false
	r.loopGen++
	r.loopRunning = true
	r.followUpModel = true
	c.state = session.StateRunning
	c.publish(session.EventRun, session.RunEvent{State: c.state})
	go c.runLoop(r, r.loopGen)
}

func (s *Session) recordLateToolEvidence(targetID message.EntryID, evID string, res message.Result) {
	if s.Disposed() || s.opts.ReadOnly || targetID == "" {
		return
	}
	select {
	case s.priority <- func(c *coordinator) {
		if c.lateEvidenceIDs == nil {
			c.lateEvidenceIDs = make(map[string]message.EntryID)
		}
		if _, ok := c.lateEvidenceIDs[evID]; ok {
			return
		}
		if _, ok := c.index[targetID]; !ok {
			return
		}
		id := message.EntryID(c.s.cfg.NewID("entry"))
		raw := history.Entry{
			ID: id, ParentID: targetID, Advance: false, Type: "note",
			Source: "late_evidence", ModelVisible: false, Note: res.Text, Summary: res.Text,
			EvidenceTarget: targetID,
			Evidence:       &history.EvidenceRecord{ID: evID, Target: targetID, Status: res.Status, Text: res.Text, Artifacts: slices.Clone(res.Artifacts)},
			At:             c.s.cfg.Now().UTC(),
		}
		c.lateEvidenceIDs[evID] = id
		c.appendSpecialEntry(raw, nil, false, func(c *coordinator, err error) {
			if err != nil {
				delete(c.lateEvidenceIDs, evID)
			}
		})
	}:
	case <-s.done:
	}
}
