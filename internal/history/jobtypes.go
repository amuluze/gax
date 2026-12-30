package history

import (
	"github.com/amu/gax/sdk/message"
)

type ProcessInfo struct {
	PID           int    `json:"pid,omitempty"`
	PGID          int    `json:"pgid,omitempty"`
	BirthTime     string `json:"birthTime,omitempty"`
	BootID        string `json:"bootId,omitempty"`
	LaunchID      string `json:"launchId,omitempty"`
	SupervisorPID int    `json:"supervisorId,omitempty"`
}

// JobRecord is the payload of kind="job" (always advance=false, parentId=OriginLeaf).
type JobRecord struct {
	Session       message.SessionID `json:"sessionId,omitempty"`
	JobID         message.JobID     `json:"jobId"`
	LaunchID      string            `json:"launchId,omitempty"`
	Phase         string            `json:"phase"` // starting/running/handoff/terminal/unknown/resolved
	OriginRun     message.RunID     `json:"originRun,omitempty"`
	OriginLeaf    message.EntryID   `json:"originLeaf,omitempty"`
	WorkspaceID   string            `json:"workspaceId,omitempty"`
	Service       bool              `json:"service,omitempty"`
	Background    bool              `json:"background,omitempty"`
	Shell         bool              `json:"shell,omitempty"`
	CommandID     string            `json:"commandId,omitempty"`
	Command       string            `json:"command,omitempty"` // display summary only
	Process       *ProcessInfo      `json:"process,omitempty"`
	CompletionSeq uint64            `json:"completionSeq,omitempty"`
	Status        string            `json:"status,omitempty"`
	ExitCode      *int              `json:"exitCode,omitempty"`
	Artifacts     []message.Blob    `json:"artifacts,omitempty"`
	Note          string            `json:"note,omitempty"`
}

type EvidenceRecord struct {
	ID        string               `json:"id"`
	Target    message.EntryID      `json:"target"`
	Status    message.ResultStatus `json:"status"`
	Text      string               `json:"text"`
	Artifacts []message.Blob       `json:"artifacts,omitempty"`
}

type WriteIntentRecord struct {
	Batch    uint64        `json:"batchId"`
	Ordinal  int           `json:"ordinal"`
	Resource string        `json:"resource"`
	Base     *message.Blob `json:"base,omitempty"`
	Intended *message.Blob `json:"intended"`
}
