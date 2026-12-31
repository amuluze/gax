package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

const (
	FormatName    = "gax"
	FormatVersion = 1
)

var (
	ErrInvalidHeader = errors.New("history: invalid header")
	ErrInvalidEntry  = errors.New("history: invalid entry")
	ErrCorruptMiddle = errors.New("history: corruption before end of log")
)

// Header is the first line of a native JSONL v1 session log.
type Header struct {
	Session       message.SessionID
	Generation    string
	CWD           string
	CreatedAt     time.Time
	RecoveryLeaf  message.EntryID
	RecoveryCount int
	HasRecovery   bool
}

// Entry is the pure codec representation of a history line.
type Entry struct {
	ID             message.EntryID
	ParentID       message.EntryID
	Advance        bool
	Type           string
	Batch          uint64
	Ordinal        int
	At             time.Time
	InputID        message.InputID
	Summary        string
	Command        string
	Message        *message.Message
	Synthetic      bool
	Source         string
	Note           string
	ModelVisible   bool
	CoversUpTo     message.EntryID
	Model          string
	Verification   *session.Verification
	EvidenceTarget message.EntryID
	Job            *JobRecord
	JobID          message.JobID
	CompletionSeq  uint64
	ExitCode       *int
	Evidence       *EvidenceRecord
	WriteIntent    *WriteIntentRecord
}

type headerWire struct {
	Type          string  `json:"type"`
	Format        string  `json:"format"`
	Version       int     `json:"version"`
	ID            string  `json:"id"`
	Generation    string  `json:"generation"`
	CWD           string  `json:"cwd"`
	CreatedAt     string  `json:"createdAt"`
	RecoveryLeaf  *string `json:"recoveryLeaf,omitempty"`
	RecoveryCount *int    `json:"recoveryCount,omitempty"`
}

type blobWrap struct {
	Blob message.Blob `json:"blob"`
}

type blockWire struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Blob      *message.Blob   `json:"blob,omitempty"`
	ID        message.CallID  `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Scope     *message.Scope  `json:"scope,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	Data      []byte          `json:"data,omitempty"`
}

type verificationWire struct {
	ID         string          `json:"id"`
	Target     message.EntryID `json:"target"`
	Conclusion string          `json:"conclusion"`
	Text       string          `json:"text"`
}

type payloadWire struct {
	Role         string               `json:"role,omitempty"`
	InputID      message.InputID      `json:"inputId,omitempty"`
	Content      []blockWire          `json:"content,omitempty"`
	ToolCallID   message.CallID       `json:"toolCallId,omitempty"`
	Status       message.ResultStatus `json:"status,omitempty"`
	Images       []blobWrap           `json:"images,omitempty"`
	Artifacts    []message.Blob       `json:"artifacts,omitempty"`
	RawBlob      *message.Blob        `json:"rawBlob,omitempty"`
	Synthetic    bool                 `json:"synthetic,omitempty"`
	Text         string               `json:"text,omitempty"`
	Source       string               `json:"source,omitempty"`
	ModelVisible *bool                `json:"modelVisible,omitempty"`
	CoversUpTo   message.EntryID      `json:"coversUpTo,omitempty"`
	Summary      []blockWire          `json:"summary,omitempty"`
	Model        string               `json:"model,omitempty"`
	Verification *verificationWire    `json:"verification,omitempty"`

	SessionID      message.SessionID  `json:"sessionId,omitempty"`
	JobID          message.JobID      `json:"jobId,omitempty"`
	LaunchID       string             `json:"launchId,omitempty"`
	Phase          string             `json:"phase,omitempty"`
	OriginRun      message.RunID      `json:"originRun,omitempty"`
	OriginLeaf     message.EntryID    `json:"originLeaf,omitempty"`
	WorkspaceID    string             `json:"workspaceId,omitempty"`
	Service        bool               `json:"service,omitempty"`
	Background     bool               `json:"background,omitempty"`
	Shell          bool               `json:"shell,omitempty"`
	CommandID      string             `json:"commandId,omitempty"`
	Command        string             `json:"command,omitempty"`
	Process        *ProcessInfo       `json:"process,omitempty"`
	CompletionSeq  uint64             `json:"completionSeq,omitempty"`
	ExitCode       *int               `json:"exitCode,omitempty"`
	Note           string             `json:"note,omitempty"`
	Evidence       *EvidenceRecord    `json:"evidence,omitempty"`
	WriteIntent    *WriteIntentRecord `json:"writeIntent,omitempty"`
	EvidenceTarget message.EntryID    `json:"evidenceTarget,omitempty"`
}

type entryWire struct {
	Type     string          `json:"type"`
	ID       message.EntryID `json:"id"`
	ParentID *string         `json:"parentId"`
	Advance  bool            `json:"advance"`
	Kind     string          `json:"kind"`
	BatchID  uint64          `json:"batchId,omitempty"`
	Ordinal  *int            `json:"ordinal,omitempty"`
	TS       string          `json:"ts"`
	Payload  json.RawMessage `json:"payload"`
}

// NewHeader encodes a fresh session header line without a trailing newline.
func NewHeader(sessionID, generation, cwd string, now time.Time) ([]byte, error) {
	if sessionID == "" || generation == "" {
		return nil, fmt.Errorf("%w: empty session id or generation", ErrInvalidHeader)
	}
	return EncodeHeader(Header{
		Session:    message.SessionID(sessionID),
		Generation: generation,
		CWD:        cwd,
		CreatedAt:  now.UTC(),
	})
}

// EncodeHeader encodes h as a header JSON line without a trailing newline.
func EncodeHeader(h Header) ([]byte, error) {
	if h.Session == "" || h.Generation == "" {
		return nil, fmt.Errorf("%w: empty session id or generation", ErrInvalidHeader)
	}
	created := h.CreatedAt
	if created.IsZero() {
		created = time.Unix(0, 0).UTC()
	}
	w := headerWire{
		Type:       "session",
		Format:     FormatName,
		Version:    FormatVersion,
		ID:         string(h.Session),
		Generation: h.Generation,
		CWD:        h.CWD,
		CreatedAt:  created.UTC().Format(time.RFC3339Nano),
	}
	if h.HasRecovery {
		leaf := string(h.RecoveryLeaf)
		count := h.RecoveryCount
		w.RecoveryLeaf = &leaf
		w.RecoveryCount = &count
	}
	return json.Marshal(w)
}

// ParseHeader decodes and validates a single header line (without LF).
func ParseHeader(line []byte) (Header, error) {
	var w headerWire
	if err := json.Unmarshal(line, &w); err != nil {
		return Header{}, fmt.Errorf("%w: %v", ErrInvalidHeader, err)
	}
	if w.Type != "session" || w.Format != FormatName {
		return Header{}, fmt.Errorf("%w: type=%q format=%q", ErrInvalidHeader, w.Type, w.Format)
	}
	if w.Version > FormatVersion || w.Version < 1 {
		return Header{}, fmt.Errorf("%w: unsupported version %d", ErrInvalidHeader, w.Version)
	}
	if w.ID == "" || w.Generation == "" {
		return Header{}, fmt.Errorf("%w: empty id or generation", ErrInvalidHeader)
	}
	ts, err := time.Parse(time.RFC3339Nano, w.CreatedAt)
	if err != nil {
		return Header{}, fmt.Errorf("%w: bad createdAt: %v", ErrInvalidHeader, err)
	}
	h := Header{
		Session:    message.SessionID(w.ID),
		Generation: w.Generation,
		CWD:        w.CWD,
		CreatedAt:  ts.UTC(),
	}
	if w.RecoveryLeaf != nil || w.RecoveryCount != nil {
		h.HasRecovery = true
		if w.RecoveryLeaf != nil {
			h.RecoveryLeaf = message.EntryID(*w.RecoveryLeaf)
		}
		if w.RecoveryCount != nil {
			if *w.RecoveryCount < 0 {
				return Header{}, fmt.Errorf("%w: negative recoveryCount", ErrInvalidHeader)
			}
			h.RecoveryCount = *w.RecoveryCount
		}
	}
	return h, nil
}

// FromHistoryItem converts a session.HistoryItem into a codec Entry.
func FromHistoryItem(h session.HistoryItem) Entry {
	e := Entry{
		ID:           h.ID,
		ParentID:     h.ParentID,
		Advance:      h.Advance,
		Type:         h.Type,
		Batch:        h.Batch,
		Ordinal:      h.Ordinal,
		At:           h.At,
		InputID:      h.InputID,
		Summary:      h.Summary,
		Command:      h.Command,
		Synthetic:    h.Synthetic,
		Source:       h.Source,
		ModelVisible: h.ModelVisible,
		JobID:        h.JobID,
		CoversUpTo:   h.CoversUpTo,
	}
	if h.ExitCode != nil {
		code := *h.ExitCode
		e.ExitCode = &code
	}
	if h.Message != nil {
		m := h.Message.Clone()
		e.Message = &m
	}
	if h.Verification != nil {
		v := *h.Verification
		e.Verification = &v
		e.Source = "verification"
	}
	if e.Type == "note" && e.Verification == nil {
		e.Note = h.Summary
	}
	e.EvidenceTarget = h.EvidenceTarget
	return e
}

// EntryFromHistoryItem is an alias for FromHistoryItem.
func EntryFromHistoryItem(h session.HistoryItem) Entry { return FromHistoryItem(h) }

// ToHistoryItem converts e into a session.HistoryItem.
func (e Entry) ToHistoryItem() session.HistoryItem { return ToHistoryItem(e) }

// ToHistoryItem converts a codec Entry into a session.HistoryItem.
func ToHistoryItem(e Entry) session.HistoryItem {
	h := session.HistoryItem{
		InputID:      e.InputID,
		At:           e.At,
		Advance:      e.Advance,
		Batch:        e.Batch,
		Ordinal:      e.Ordinal,
		ID:           e.ID,
		ParentID:     e.ParentID,
		Type:         e.Type,
		Summary:      e.Summary,
		Command:      e.Command,
		Synthetic:    e.Synthetic,
		Source:       e.Source,
		ModelVisible: e.ModelVisible,
		JobID:        e.JobID,
		CoversUpTo:   e.CoversUpTo,
	}
	if e.ExitCode != nil {
		code := *e.ExitCode
		h.ExitCode = &code
	}
	if e.Verification != nil {
		v := *e.Verification
		h.Verification = &v
	}
	if e.Type == "note" && e.Note != "" {
		h.Summary = e.Note
	}
	if e.Job != nil {
		h.Type = "job"
		h.Advance = false
		if h.Summary == "" {
			h.Summary = e.Job.Command
		}
		if h.Summary == "" {
			h.Summary = e.Job.Phase
		}
	}
	h.EvidenceTarget = e.EvidenceTarget
	if e.Message != nil {
		m := e.Message.Clone()
		h.Message = &m
	}
	return h
}

func blocksFromParts(parts []message.Part) ([]blockWire, error) {
	out := make([]blockWire, 0, len(parts))
	for _, p := range parts {
		switch v := p.(type) {
		case message.Text:
			out = append(out, blockWire{Type: "text", Text: string(v)})
		case message.Attachment:
			b := v.Ref
			out = append(out, blockWire{Type: "image", Blob: &b})
		case message.Call:
			args := bytes.TrimSpace([]byte(v.Arguments))
			if len(args) == 0 {
				args = []byte("{}")
			}
			if !json.Valid(args) || args[0] != '{' {
				return nil, fmt.Errorf("%w: toolCall %s arguments must be a JSON object", ErrInvalidEntry, v.ID)
			}
			out = append(out, blockWire{Type: "toolCall", ID: v.ID, Name: v.Name, Arguments: json.RawMessage(append([]byte(nil), args...))})
		case message.Opaque:
			sc := v.Scope
			out = append(out, blockWire{Type: "opaque", Scope: &sc, Kind: v.Kind, Data: append([]byte(nil), v.Data...)})
		default:
			return nil, fmt.Errorf("%w: unsupported part type %T", ErrInvalidEntry, p)
		}
	}
	return out, nil
}

func partsFromBlocks(blocks []blockWire) ([]message.Part, error) {
	out := make([]message.Part, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, message.Text(b.Text))
		case "image":
			if b.Blob == nil {
				return nil, fmt.Errorf("%w: image block missing blob", ErrInvalidEntry)
			}
			out = append(out, message.Attachment{Ref: *b.Blob})
		case "toolCall":
			if b.ID == "" {
				return nil, fmt.Errorf("%w: toolCall missing id", ErrInvalidEntry)
			}
			args := b.Arguments
			if len(bytes.TrimSpace(args)) == 0 {
				args = json.RawMessage("{}")
			}
			if !json.Valid(args) || bytes.TrimSpace(args)[0] != '{' {
				return nil, fmt.Errorf("%w: toolCall %s arguments not object", ErrInvalidEntry, b.ID)
			}
			out = append(out, message.Call{ID: b.ID, Name: b.Name, Arguments: string(args)})
		case "opaque":
			var sc message.Scope
			if b.Scope != nil {
				sc = *b.Scope
			}
			out = append(out, message.Opaque{Scope: sc, Kind: b.Kind, Data: append([]byte(nil), b.Data...)})
		default:
			return nil, fmt.Errorf("%w: unknown content block type %q", ErrInvalidEntry, b.Type)
		}
	}
	return out, nil
}

// EncodeEntry encodes one entry line without a trailing newline.
func EncodeEntry(e Entry) ([]byte, error) {
	if e.ID == "" {
		return nil, fmt.Errorf("%w: empty id", ErrInvalidEntry)
	}
	kind := e.Type
	if kind == "" {
		kind = "message"
	}
	adv := e.Advance
	var pid *string
	if e.ParentID != "" {
		s := string(e.ParentID)
		pid = &s
	}
	ts := e.At
	if ts.IsZero() {
		ts = time.Unix(0, 0).UTC()
	}
	w := entryWire{
		Type:     "entry",
		ID:       e.ID,
		ParentID: pid,
		Advance:  adv,
		Kind:     kind,
		BatchID:  e.Batch,
		TS:       ts.UTC().Format(time.RFC3339Nano),
	}
	pw := payloadWire{}
	isToolResult := false
	if e.Message != nil {
		for _, p := range e.Message.Parts {
			if _, ok := p.(message.Result); ok {
				isToolResult = true
			}
		}
		if e.Message.Role == "tool" {
			isToolResult = true
		}
	}

	if kind == "job" || e.Job != nil {
		w.Kind = "job"
		w.Advance = false
		parent := e.ParentID
		if e.Job != nil {
			j := *e.Job
			if parent == "" {
				parent = j.OriginLeaf
			}
			pw.SessionID = j.Session
			pw.JobID = j.JobID
			pw.LaunchID = j.LaunchID
			pw.Phase = j.Phase
			pw.OriginRun = j.OriginRun
			pw.WorkspaceID = j.WorkspaceID
			pw.Service = j.Service
			pw.Background = j.Background
			pw.Shell = j.Shell
			pw.CommandID = j.CommandID
			pw.Command = j.Command
			pw.Process = j.Process
			pw.CompletionSeq = j.CompletionSeq
			pw.Status = message.ResultStatus(j.Status)
			pw.ExitCode = j.ExitCode
			pw.Artifacts = append([]message.Blob(nil), j.Artifacts...)
			pw.Note = j.Note
		}
		pw.OriginLeaf = parent
		if parent != "" {
			s := string(parent)
			w.ParentID = &s
		} else {
			w.ParentID = nil
		}
	} else if isToolResult {
		var res message.Result
		found := false
		if e.Message != nil {
			for _, p := range e.Message.Parts {
				if r, ok := p.(message.Result); ok {
					res = r
					found = true
					break
				}
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: tool result entry missing Result part", ErrInvalidEntry)
		}
		pw.Role = "toolResult"
		pw.ToolCallID = res.For
		pw.Status = res.Status
		pw.Content = []blockWire{{Type: "text", Text: res.Text}}
		for _, im := range res.Images {
			b := im.Ref
			pw.Images = append(pw.Images, blobWrap{Blob: b})
		}
		pw.Artifacts = append([]message.Blob(nil), res.Artifacts...)
		if res.RawBlob != nil {
			b := *res.RawBlob
			pw.RawBlob = &b
		}
		pw.Synthetic = e.Synthetic
		ord := e.Ordinal
		w.Ordinal = &ord
	} else if kind == "message" {
		if e.Message == nil {
			return nil, fmt.Errorf("%w: message entry missing Message", ErrInvalidEntry)
		}
		pw.Role = e.Message.Role
		pw.InputID = e.InputID
		content, err := blocksFromParts(e.Message.Parts)
		if err != nil {
			return nil, err
		}
		pw.Content = content
	} else {
		// Non-message kinds (note, compaction, meta_change, job, exec_start, ...).
		if e.InputID != "" {
			pw.InputID = e.InputID
		}
		switch kind {
		case "note":
			pw.Source = e.Source
			pw.Command = e.Command
			if pw.Source == "" && e.Verification != nil {
				pw.Source = "verification"
			}
			mv := e.ModelVisible
			pw.ModelVisible = &mv
			text := e.Note
			if text == "" {
				text = e.Summary
			}
			pw.Text = text
			if e.Verification != nil {
				pw.Verification = &verificationWire{
					ID:         e.Verification.ID,
					Target:     e.Verification.Target,
					Conclusion: e.Verification.Conclusion,
					Text:       e.Verification.Text,
				}
			}
			pw.JobID = e.JobID
			pw.CompletionSeq = e.CompletionSeq
			pw.ExitCode = e.ExitCode
			pw.Evidence = e.Evidence
			pw.WriteIntent = e.WriteIntent
			pw.EvidenceTarget = e.EvidenceTarget
		case "compaction":
			pw.CoversUpTo = e.CoversUpTo
			pw.Model = e.Model
			if e.Summary != "" {
				pw.Summary = []blockWire{{Type: "text", Text: e.Summary}}
			}
		}
	}
	raw, err := json.Marshal(pw)
	if err != nil {
		return nil, err
	}
	w.Payload = raw
	return json.Marshal(w)
}

// DecodeEntry decodes one entry line (without trailing newline): the inverse
// of EncodeEntry for targeted cold reads (G89/G96), through the same
// per-line validation DecodeLines applies.
func DecodeEntry(line []byte) (Entry, error) { return decodeEntryLine(line) }

func decodeEntryLine(line []byte) (Entry, error) {
	var w entryWire
	if err := json.Unmarshal(line, &w); err != nil {
		return Entry{}, fmt.Errorf("%w: %v", ErrInvalidEntry, err)
	}
	if w.Type != "entry" || w.ID == "" || w.Kind == "" {
		return Entry{}, fmt.Errorf("%w: bad envelope", ErrInvalidEntry)
	}
	ts, err := time.Parse(time.RFC3339Nano, w.TS)
	if err != nil {
		return Entry{}, fmt.Errorf("%w: bad ts: %v", ErrInvalidEntry, err)
	}
	e := Entry{
		ID:      w.ID,
		Advance: w.Advance,
		Type:    w.Kind,
		Batch:   w.BatchID,
		At:      ts.UTC(),
	}
	if w.ParentID != nil {
		e.ParentID = message.EntryID(*w.ParentID)
	}
	if w.Ordinal != nil {
		e.Ordinal = *w.Ordinal
	}
	var pw payloadWire
	if err := json.Unmarshal(w.Payload, &pw); err != nil {
		return Entry{}, fmt.Errorf("%w: bad payload: %v", ErrInvalidEntry, err)
	}
	switch pw.Role {
	case "toolResult":
		var texts []string
		for _, b := range pw.Content {
			if b.Type != "text" {
				return Entry{}, fmt.Errorf("%w: non-text block in toolResult content", ErrInvalidEntry)
			}
			texts = append(texts, b.Text)
		}
		res := message.Result{
			For:    pw.ToolCallID,
			Status: pw.Status,
		}
		if len(texts) > 0 {
			res.Text = joinStrings(texts)
		}
		for _, im := range pw.Images {
			res.Images = append(res.Images, message.Attachment{Ref: im.Blob})
		}
		res.Artifacts = append([]message.Blob(nil), pw.Artifacts...)
		if pw.RawBlob != nil {
			b := *pw.RawBlob
			res.RawBlob = &b
		}
		if res.For == "" {
			return Entry{}, fmt.Errorf("%w: toolResult missing toolCallId", ErrInvalidEntry)
		}
		e.Message = &message.Message{Role: "tool", Parts: []message.Part{res}}
		e.Synthetic = pw.Synthetic
	case "user", "assistant":
		parts, err := partsFromBlocks(pw.Content)
		if err != nil {
			return Entry{}, err
		}
		e.Message = &message.Message{Role: pw.Role, Parts: parts}
		e.InputID = pw.InputID
	case "": // Non-message payload.
		switch e.Type {
		case "job":
			if pw.JobID == "" || pw.Phase == "" {
				return Entry{}, fmt.Errorf("%w: job record missing jobId or phase", ErrInvalidEntry)
			}
			e.Advance = false
			e.Job = &JobRecord{
				Session:       pw.SessionID,
				JobID:         pw.JobID,
				LaunchID:      pw.LaunchID,
				Phase:         pw.Phase,
				OriginRun:     pw.OriginRun,
				OriginLeaf:    e.ParentID,
				WorkspaceID:   pw.WorkspaceID,
				Service:       pw.Service,
				Background:    pw.Background,
				Shell:         pw.Shell,
				CommandID:     pw.CommandID,
				Command:       pw.Command,
				Process:       pw.Process,
				CompletionSeq: pw.CompletionSeq,
				Status:        string(pw.Status),
				ExitCode:      pw.ExitCode,
				Artifacts:     append([]message.Blob(nil), pw.Artifacts...),
				Note:          pw.Note,
			}
			if pw.Artifacts == nil {
				e.Job.Artifacts = nil
			}
			e.Summary = e.Job.Command
		case "note":
			e.Source = pw.Source
			e.Command = pw.Command
			e.Note = pw.Text
			e.Summary = pw.Text
			if pw.ModelVisible != nil {
				e.ModelVisible = *pw.ModelVisible
			}
			e.JobID = pw.JobID
			e.CompletionSeq = pw.CompletionSeq
			e.ExitCode = pw.ExitCode
			e.Evidence = pw.Evidence
			e.WriteIntent = pw.WriteIntent
			e.EvidenceTarget = pw.EvidenceTarget
			if e.EvidenceTarget == "" && pw.Evidence != nil {
				e.EvidenceTarget = pw.Evidence.Target
			}
			if pw.Verification != nil {
				e.Verification = &session.Verification{
					ID:         pw.Verification.ID,
					Target:     pw.Verification.Target,
					Conclusion: pw.Verification.Conclusion,
					Text:       pw.Verification.Text,
				}
				if e.Source == "" {
					e.Source = "verification"
				}
			}
		case "compaction":
			e.CoversUpTo = pw.CoversUpTo
			e.Model = pw.Model
			if len(pw.Summary) > 0 {
				parts, err := partsFromBlocks(pw.Summary)
				if err != nil {
					return Entry{}, err
				}
				for _, p := range parts {
					if t, ok := p.(message.Text); ok {
						e.Summary += string(t)
					}
				}
			}
		}
		e.InputID = pw.InputID
	default:
		return Entry{}, fmt.Errorf("%w: unsupported payload role %q", ErrInvalidEntry, pw.Role)
	}
	return e, nil
}

func joinStrings(parts []string) string {
	var b bytes.Buffer
	for _, s := range parts {
		b.WriteString(s)
	}
	return b.String()
}

// EncodeFull encodes header and entries as canonical JSONL v1 (trailing LF on every line).
func EncodeFull(header Header, entries []Entry) ([]byte, error) {
	hb, err := EncodeHeader(header)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Write(hb)
	buf.WriteByte('\n')
	for _, e := range entries {
		eb, err := EncodeEntry(e)
		if err != nil {
			return nil, err
		}
		buf.Write(eb)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func hasNonEmptyLine(rest []byte) bool {
	for len(rest) > 0 {
		nl := bytes.IndexByte(rest, '\n')
		var line []byte
		if nl < 0 {
			line = rest
			rest = nil
		} else {
			line = rest[:nl]
			rest = rest[nl+1:]
		}
		if len(bytes.TrimSpace(line)) > 0 {
			return true
		}
	}
	return false
}

// DecodeLines decodes a JSONL log, returning the valid complete prefix, and the byte
// offset where a bad tail begins. badTailOffset equals the valid prefix byte length.
// Complete corruption followed by further non-empty lines is reported as an error.
func DecodeLines(r io.Reader) (header Header, entries []Entry, badTailOffset int64, err error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Header{}, nil, 0, err
	}
	if len(data) == 0 {
		return Header{}, nil, 0, fmt.Errorf("%w: empty log", ErrInvalidHeader)
	}
	seen := make(map[message.EntryID]struct{})
	offset := 0
	lineNo := 0
	for offset < len(data) {
		rest := data[offset:]
		nl := bytes.IndexByte(rest, '\n')
		if nl < 0 {
			// Final physical line without LF is always a bad tail.
			if lineNo == 0 {
				return Header{}, nil, 0, fmt.Errorf("%w: incomplete header line", ErrInvalidHeader)
			}
			return header, entries, int64(offset), nil
		}
		raw := rest[:nl]
		trimmed := bytes.TrimSpace(raw)
		nextOffset := offset + nl + 1
		if lineNo == 0 {
			if len(trimmed) == 0 {
				return Header{}, nil, 0, fmt.Errorf("%w: blank header line", ErrInvalidHeader)
			}
			h, herr := ParseHeader(trimmed)
			if herr != nil {
				return Header{}, nil, 0, herr
			}
			header = h
			seen[message.EntryID("")] = struct{}{}
			offset = nextOffset
			lineNo++
			continue
		}
		if len(trimmed) == 0 {
			if hasNonEmptyLine(data[nextOffset:]) {
				return header, entries, int64(offset), fmt.Errorf("%w: blank line at byte %d before later lines", ErrCorruptMiddle, offset)
			}
			return header, entries, int64(offset), nil
		}
		e, derr := decodeEntryLine(trimmed)
		if derr == nil {
			if e.ID == "" {
				return header, entries, int64(offset), fmt.Errorf("%w: empty id at byte %d", ErrInvalidEntry, offset)
			}
			if _, dup := seen[e.ID]; dup {
				return header, entries, int64(offset), fmt.Errorf("%w: duplicate id %s at byte %d", ErrInvalidEntry, e.ID, offset)
			}
			if e.ParentID != "" {
				if _, ok := seen[e.ParentID]; !ok {
					return header, entries, int64(offset), fmt.Errorf("%w: unknown or forward parentId %s for %s at byte %d", ErrInvalidEntry, e.ParentID, e.ID, offset)
				}
			}
		}
		if derr != nil {
			if hasNonEmptyLine(data[nextOffset:]) {
				return header, entries, int64(offset), fmt.Errorf("%w at byte %d: %v", ErrCorruptMiddle, offset, derr)
			}
			return header, entries, int64(offset), nil
		}
		seen[e.ID] = struct{}{}
		entries = append(entries, e)
		offset = nextOffset
		lineNo++
	}
	return header, entries, int64(len(data)), nil
}
