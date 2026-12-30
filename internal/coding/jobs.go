package coding

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/jobs"
	"github.com/amu/gax/internal/shell"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (s *Session) Jobs() session.JobControl { return s }

// Exported narrow hooks used by sdk's Runtime-wide jobs.Manager to reach the
// owning session without importing sdk/coding in the reverse direction.
func (s *Session) IsReadOnlyHandle() bool { return s.opts.ReadOnly }
func (s *Session) IsFullyClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}
func (s *Session) RecordJobSync(ctx context.Context, rec jobs.Record) error {
	return s.syncJobRecordFromManager(ctx, rec)
}
func (s *Session) PublishJobOutput(ctx context.Context, r io.Reader) (message.Blob, error) {
	return s.putToolBlob(ctx, "text/plain", r)
}
func (s *Session) NotifyJobChange(sum jobs.Summary) {
	s.jobSummaryChanged(s.id, sum)
}
func (s *Session) NotifyJobTerminal(sum jobs.Summary) {
	s.jobTerminalRecorded(s.id, sum)
}
func (s *Session) NotifyJobSaveError(err error) {
	s.jobSaveError(s.id, err)
}

func toSessionJobSummary(j jobs.Summary) session.JobSummary {
	return session.JobSummary{
		WorkspaceID: j.WorkspaceID, NeedsReview: j.NeedsReview, Service: j.Service,
		OriginRun: j.OriginRun, ID: j.ID, State: session.JobState(j.State),
		Command: j.Command, OriginLeaf: j.OriginLeaf, StartedAt: j.StartedAt,
		ExitCode: copyInt(j.ExitCode),
	}
}

func toSessionJobSummaries(in []jobs.Summary) []session.JobSummary {
	out := make([]session.JobSummary, 0, len(in))
	for _, j := range in {
		out = append(out, toSessionJobSummary(j))
	}
	return out
}

func copyInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (s *Session) jobSummaries() []session.JobSummary {
	if s.jobsSvc == nil {
		return nil
	}
	return toSessionJobSummaries(s.jobsSvc.List(s.id))
}

func (s *Session) List(ctx context.Context) ([]session.JobSummary, error) {
	if s.Disposed() {
		return nil, session.ErrClosed
	}
	if s.jobsSvc == nil {
		return nil, nil
	}
	return s.jobSummaries(), nil
}

func (s *Session) ReadOutput(ctx context.Context, id message.JobID, from uint64, limit int) (session.JobOutput, error) {
	if err := ctx.Err(); err != nil {
		return session.JobOutput{}, err
	}
	if s.Disposed() {
		return session.JobOutput{}, session.ErrClosed
	}
	if s.jobsSvc == nil {
		return session.JobOutput{}, session.ErrJobUnknown
	}
	out, err := s.jobsSvc.ReadOutput(s.id, id, from, limit)
	if err != nil {
		return session.JobOutput{}, mapJobError(err)
	}
	res := session.JobOutput{From: out.From, Truncated: out.Truncated, Cursor: out.Cursor, Text: out.Text, EOF: out.EOF}
	if out.FullRef != nil {
		b := *out.FullRef
		res.FullRef = &b
	}
	return res, nil
}

func (s *Session) Cancel(ctx context.Context, id message.JobID) (session.JobSummary, error) {
	if s.opts.ReadOnly {
		return session.JobSummary{}, session.ErrReadOnly
	}
	if s.Disposed() {
		return session.JobSummary{}, session.ErrClosed
	}
	if s.jobsSvc == nil {
		return session.JobSummary{}, session.ErrJobUnknown
	}
	sum, err := s.jobsSvc.Cancel(ctx, s.id, id)
	if err != nil {
		return toSessionJobSummary(sum), mapJobError(err)
	}
	return toSessionJobSummary(sum), nil
}

func (s *Session) ResolveUnknown(ctx context.Context, id message.JobID, note string) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	if s.Disposed() {
		return session.ErrClosed
	}
	if s.jobsSvc == nil {
		return session.ErrJobUnknown
	}
	_, err := s.jobsSvc.ResolveUnknown(ctx, s.id, id, note)
	return mapJobError(err)
}

func mapJobError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, jobs.ErrJobNotFound):
		return session.ErrJobUnknown
	case errors.Is(err, jobs.ErrNotUnknown), errors.Is(err, jobs.ErrConflict), errors.Is(err, jobs.ErrQuota):
		return session.ErrConflict
	default:
		return err
	}
}

func (s *Session) publishOutputBlob(ctx context.Context, sid message.SessionID, r io.Reader) (message.Blob, error) {
	return s.putToolBlob(ctx, "text/plain", r)
}

func (s *Session) putToolBlob(ctx context.Context, mediaType string, r io.Reader) (message.Blob, error) {
	if s.cfg.Blobs == nil {
		return message.Blob{}, session.ErrUnsupported
	}
	b, err := s.cfg.Blobs.Put(ctx, s.id, mediaType, r)
	if err != nil {
		return message.Blob{}, err
	}
	s.blobMu.Lock()
	if s.blobs == nil {
		s.blobs = make(map[string]message.Blob)
	}
	s.blobs[b.ID] = b
	s.blobMu.Unlock()
	return b, nil
}

func (s *Session) syncJobRecordFromManager(ctx context.Context, rec jobs.Record) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	raw := jobRecordToHistory(s.id, rec, s.cfg.Now().UTC())
	return s.appendSpecialEntrySync(ctx, raw, jobClaimMutate(rec.Phase, rec.Summary, rec.AlsoRemoveClaims))
}

func (s *Session) jobSummaryChanged(sid message.SessionID, sum jobs.Summary) {
	if sid != s.id {
		return
	}
	c := make(chan struct{}, 1)
	select {
	case s.priority <- func(c0 *coordinator) {
		c0.publish(session.EventJobs, session.JobEvent{Job: toSessionJobSummary(sum), CompletionSeq: nonTerminalSeq(sum)})
		c <- struct{}{}
	}:
		select {
		case <-c:
		case <-s.done:
		}
	case <-s.done:
	}
}

func nonTerminalSeq(sum jobs.Summary) uint64 {
	if sum.State == jobs.StateCompleted || sum.State == jobs.StateFailed || sum.State == jobs.StateCanceled {
		return sum.CompletionSeq
	}
	return 0
}

func (s *Session) jobTerminalRecorded(sid message.SessionID, sum jobs.Summary) {
	if sid != s.id {
		return
	}
	select {
	case s.priority <- func(c *coordinator) { c.handleJobTerminal(sum) }:
	case <-s.done:
	}
}

func (s *Session) jobSaveError(sid message.SessionID, err error) {
	if sid != s.id {
		return
	}
	select {
	case s.priority <- func(c *coordinator) {
		if c.saveErr == nil && err != nil {
			c.saveErr = err
			c.notifySaveError()
		}
	}:
	case <-s.done:
	}
}

func jobRecordToHistory(sid message.SessionID, rec jobs.Record, now time.Time) history.Entry {
	pid := rec.Summary.OriginLeaf
	j := &history.JobRecord{
		Session: sid, JobID: rec.Summary.ID, LaunchID: rec.Summary.LaunchID,
		Phase: rec.Phase, OriginRun: rec.Summary.OriginRun, OriginLeaf: pid,
		WorkspaceID: rec.Summary.WorkspaceID, Service: rec.Summary.Service,
		Background: rec.Summary.Background, Shell: rec.Summary.Shell,
		CommandID: rec.CommandID, Command: rec.Summary.Command,
		Process: toHistoryProcess(rec.Process), CompletionSeq: rec.Summary.CompletionSeq,
		Status: rec.Status, ExitCode: copyInt(rec.ExitCode), Note: rec.Note,
	}
	if rec.ExitCode != nil && j.ExitCode == nil {
		j.ExitCode = copyInt(rec.ExitCode)
	}
	if rec.Phase == "terminal" && j.CompletionSeq == 0 {
		j.CompletionSeq = 1
	}
	j.Artifacts = append(j.Artifacts, rec.Artifacts...)
	if rec.FullRef != nil {
		j.Artifacts = append(j.Artifacts, *rec.FullRef)
	}
	summary := rec.Summary.Command
	if summary == "" {
		summary = rec.Phase
	}
	return history.Entry{
		ID: message.EntryID(""), ParentID: pid, Advance: false, Type: "job",
		At: now, Summary: summary, Job: j,
	}
}

func toHistoryProcess(p *shell.ProcessIdentity) *history.ProcessInfo {
	if p == nil {
		return nil
	}
	return &history.ProcessInfo{PID: p.PID, PGID: p.PGID, BirthTime: p.BirthTime, BootID: p.BootID, LaunchID: p.LaunchID, SupervisorPID: p.SupervisorPID}
}

func firstEntryID(vals ...message.EntryID) message.EntryID {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func jobClaimMutate(phase string, sum jobs.Summary, alsoRemove []message.JobID) func(*journal.Manifest) {
	switch phase {
	case "starting":
		if sum.Shell {
			return nil // shell supervision is tracked by its own kind=job records
		}
		return func(m *journal.Manifest) {
			for _, cl := range m.Claims {
				if cl.JobID == sum.ID {
					return
				}
			}
			m.Claims = append(m.Claims, journal.ProcessClaim{JobID: sum.ID, LaunchID: sum.LaunchID, WorkspaceID: sum.WorkspaceID, Service: sum.Service})
		}
	case "terminal", "resolved":
		remove := map[message.JobID]bool{sum.ID: true}
		for _, id := range alsoRemove {
			remove[id] = true
		}
		return func(m *journal.Manifest) {
			kept := m.Claims[:0]
			for _, cl := range m.Claims {
				if !remove[cl.JobID] {
					kept = append(kept, cl)
				}
			}
			m.Claims = kept
		}
	default:
		return nil
	}
}

func (s *Session) externalClaimConflict(ctx context.Context) (string, error) {
	if s.jobsSvc == nil {
		return "", nil
	}
	ws, err := call(ctx, s, func(c *coordinator) (string, error) { return c.workspaceID, nil })
	if err != nil {
		return "", err
	}
	manifests, err := s.cfg.Meta.ListManifests(ctx, journal.Ready)
	if err != nil {
		return "", err
	}
	for _, m := range manifests {
		if m.Session == s.id || m.State != journal.Ready {
			continue
		}
		for _, cl := range m.Claims {
			if cl.WorkspaceID != "" && ws != "" && cl.WorkspaceID != ws {
				continue
			}
			// Active jobs known to our shared manager hold the in-process Gate and
			// are serialized there; claims unknown here belong to another Runtime or
			// are unresolved and must block conflicting side effects.
			liveHere := false
			for _, j := range s.jobsSvc.List(m.Session) {
				if j.ID == cl.JobID && jobSummaryIsActive(j) && !j.NeedsReview {
					liveHere = true
					break
				}
			}
			if !liveHere {
				return "job_unknown", nil
			}
		}
	}
	return "", nil
}

// appendSpecialEntrySync runs outside C and waits until the entry and its
// Manifest/Meta updates are appended, Synced and CAS-confirmed.
func (s *Session) appendSpecialEntrySync(ctx context.Context, e history.Entry, manifestMutate func(*journal.Manifest)) error {
	return s.appendSpecialEntrySyncTimeout(ctx, e, manifestMutate, true)
}

func (s *Session) appendSpecialEntrySyncMode(e history.Entry, manifestMutate func(*journal.Manifest), critical bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.appendSpecialEntrySyncTimeout(ctx, e, manifestMutate, critical)
}

func (s *Session) appendSpecialEntrySyncTimeout(ctx context.Context, e history.Entry, manifestMutate func(*journal.Manifest), critical bool) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	// s.Disposed() is set early during normal Close while C and the writer are
	// still draining terminal records. Only stop when C / writer have exited.
	select {
	case <-s.writerDone:
		return session.ErrClosed
	default:
	}
	out := make(chan error, 1)
	select {
	case s.priority <- func(c *coordinator) {
		c.appendSpecialEntry(e, manifestMutate, critical, func(c *coordinator, err error) { out <- err })
	}:
	case <-s.done:
		return session.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-out:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// appendSpecialEntry appends a non-advancing side record in C and enqueues its
// durable log write (+ Manifest claim CAS when supplied). Does not change Leaf.
func (c *coordinator) appendSpecialEntry(e history.Entry, manifestMutate func(*journal.Manifest), critical bool, finish func(*coordinator, error)) {
	if e.ID == "" {
		e.ID = message.EntryID(c.s.cfg.NewID("entry"))
	}
	if e.At.IsZero() {
		e.At = c.s.cfg.Now().UTC()
	}
	e.Advance = false
	if e.Job != nil {
		if e.Job.OriginLeaf == "" {
			e.Job.OriginLeaf = e.ParentID
		}
		if e.ParentID == "" {
			e.ParentID = e.Job.OriginLeaf
		}
	}
	// Never write a parent ID unknown to the log (would corrupt topology).
	if e.ParentID != "" {
		if _, ok := c.index[e.ParentID]; !ok {
			e.ParentID = c.stamp.View.Leaf
			if e.Job != nil {
				e.Job.OriginLeaf = e.ParentID
			}
		}
	}
	if e.ParentID != "" {
		if _, ok := c.index[e.ParentID]; !ok {
			e.ParentID = ""
		}
	}
	item := e.ToHistoryItem()
	item.ID = e.ID
	item.ParentID = e.ParentID
	item.Advance = false
	item.Type = e.Type
	if item.Summary == "" {
		item.Summary = e.Summary
	}
	c.history = append(c.history, item)
	c.index[e.ID] = len(c.history) - 1
	if c.richEntries == nil {
		c.richEntries = make(map[message.EntryID]history.Entry)
	}
	c.richEntries[e.ID] = e
	c.stamp.View.Revision++
	c.historyEvent(&item)
	c.enqueueRawWrite(&item, &e, func(m *journal.Meta) { m.EntryCount = len(c.history) }, manifestMutate, critical, finish)
}

type jobAgg struct {
	sum        jobs.Summary
	terminal   bool
	resolved   bool
	resNote    string
	statusStr  string
	pgid       int
	hadHandoff bool
}

// reconstructJobSummaries rebuilds visible job summaries from local kind=job
// records and Manifest claims. Jobs without terminal or resolved evidence are
// JobUnknown with NeedsReview=true. cleanClaims lists claims that already have
// durable terminal/resolved evidence and can be removed on writable open.
func reconstructJobSummaries(entries []history.Entry, manifest journal.Manifest, now time.Time, sid message.SessionID) (sums []jobs.Summary, cleanClaims []message.JobID) {
	order := make([]message.JobID, 0)
	byID := map[message.JobID]*jobAgg{}
	for _, e := range entries {
		if e.Type != "job" || e.Job == nil {
			continue
		}
		j := e.Job
		if j.Session != "" && j.Session != sid {
			continue // copied foreign process evidence never becomes local ownership
		}
		a := byID[j.JobID]
		if a == nil {
			a = &jobAgg{sum: jobs.Summary{
				ID: j.JobID, StartedAt: e.At, OriginLeaf: firstEntryID(j.OriginLeaf, e.ParentID),
			}}
			if a.sum.StartedAt.IsZero() {
				a.sum.StartedAt = now
			}
			byID[j.JobID] = a
			order = append(order, j.JobID)
		}
		if j.OriginRun != "" {
			a.sum.OriginRun = j.OriginRun
		}
		if j.WorkspaceID != "" {
			a.sum.WorkspaceID = j.WorkspaceID
		}
		if j.LaunchID != "" {
			a.sum.LaunchID = j.LaunchID
		}
		if j.Command != "" {
			a.sum.Command = j.Command
		}
		if j.Service {
			a.sum.Service = true
		}
		if j.Background {
			a.sum.Background = true
		}
		if j.Shell {
			a.sum.Shell = true
		}
		if j.CompletionSeq > a.sum.CompletionSeq {
			a.sum.CompletionSeq = j.CompletionSeq
		}
		if j.Process != nil && j.Process.PGID != 0 {
			a.pgid = j.Process.PGID
		}
		if j.Phase == "handoff" {
			a.hadHandoff = true
		}
		switch j.Phase {
		case "terminal":
			a.terminal = true
			a.statusStr = j.Status
			if j.ExitCode != nil {
				a.sum.ExitCode = copyInt(j.ExitCode)
			}
		case "resolved":
			a.resolved = true
			a.resNote = j.Note
		}
	}
	// jobs.AdoptForeground kills and reaps the old shell process group BEFORE
	// writing the adopted command's durable terminal record. That terminal record
	// therefore proves the matching Shell supervision process group is gone too.
	reapedPGIDs := map[int]bool{}
	for _, id := range order {
		a := byID[id]
		if a.hadHandoff && a.terminal && a.pgid != 0 {
			reapedPGIDs[a.pgid] = true
		}
	}
	for _, id := range order {
		a := byID[id]
		if a.sum.Shell && !a.terminal && !a.resolved && a.pgid != 0 && reapedPGIDs[a.pgid] {
			a.terminal = true
			a.statusStr = "canceled"
		}
		s := a.sum
		switch {
		case a.terminal:
			s.State = stateFromJobRecord(a.statusStr, s.ExitCode)
			s.NeedsReview = false
			if s.CompletionSeq == 0 {
				s.CompletionSeq = 1
			}
		case a.resolved:
			s.State = jobs.StateResolved
			s.NeedsReview = false
			s.Note = a.resNote
		default:
			s.State = jobs.StateUnknown
			s.NeedsReview = true
		}
		if s.Background || s.Service || s.NeedsReview {
			sums = append(sums, s)
		}
	}
	for _, cl := range manifest.Claims {
		a := byID[cl.JobID]
		if a != nil {
			if a.terminal || a.resolved {
				cleanClaims = append(cleanClaims, cl.JobID)
			}
			continue
		}
		// Claim without job records is still an unresolved occupancy claim and
		// must be resolvable by exact JobID (never silently ignored).
		sums = append(sums, jobs.Summary{
			ID: cl.JobID, LaunchID: cl.LaunchID, WorkspaceID: cl.WorkspaceID,
			Service: cl.Service, State: jobs.StateUnknown, NeedsReview: true, StartedAt: now,
			Command: "(manifest claim without job record)",
		})
	}
	return sums, cleanClaims
}

func stateFromJobRecord(status string, exit *int) jobs.State {
	switch strings.ToLower(status) {
	case "completed", "ok":
		return jobs.StateCompleted
	case "canceled", "cancelled":
		return jobs.StateCanceled
	case "failed", "error":
		return jobs.StateFailed
	}
	if exit != nil && *exit == 0 {
		return jobs.StateCompleted
	}
	return jobs.StateFailed
}
