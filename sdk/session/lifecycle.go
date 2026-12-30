package session

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"io"
)

type Session interface {
	Flush(context.Context) (SavePoint, error) // 不关闭会话，不等待未来工作
	ID() message.SessionID
	Control() Control
	Inbox() Inbox
	Config() ConfigControl
	Observer() Observer
	Tree() Tree
	History() HistoryControl
	Jobs() JobControl
	PutAttachment(context.Context, string, io.Reader) (message.Blob, error)
	OpenAttachment(context.Context, message.Blob) (io.ReadCloser, error)
	BeginDispose()
	Close(context.Context) error
}
