package session

import (
	"context"

	"github.com/amu/gax/sdk/message"
)

type Cut struct {
	View  ViewID
	Entry message.EntryID
}

type DraftDecision struct {
	ExpectedRevision uint64
	Action           string // preserve | stage | replace
}

type Draft struct {
	Text  string
	Files []message.Blob
}

type Tree interface {
	Navigate(context.Context, Cut, DraftDecision) (Draft, error)
	Branch(context.Context, Cut) (Session, Draft, error)
	Fork(context.Context, *Cut) (Session, error)
}

type ExportRequest struct {
	Mode         string // 空同 share；backup / rescue 须显式选择
	IncludeBlobs bool
	TargetDir    string // 独立新目录，不可覆盖源或位于源目录内
}

type ExportResult struct {
	Entries        int
	ContainsOpaque bool
	Lossy          []string
	Point          SavePoint
}

// CompactRequest identifies a cumulative compaction operation by OperationID.
type CompactRequest struct {
	OperationID string
	Run         message.RunID
	Reason      string
}

type CompactReceipt struct {
	Entry    message.EntryID
	Revision uint64
	Written  bool
	Reason   string
}

type HistoryControl interface {
	RecordVerification(context.Context, Verification) (message.EntryID, error)
	Export(context.Context, ExportRequest) (ExportResult, error)
	Compact(context.Context, CompactRequest) (CompactReceipt, error)
	CancelCompact(context.Context, string) error
}
