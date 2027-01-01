package ui

import (
	"strconv"
	"strings"

	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

// transcriptRow is one row of the virtualized session output window. Keys are
// stable across layout refreshes; rows whose statically captured content can
// change fold a fingerprint of that content into the key so the measured list
// replaces the row the way Each did, while live stream rows keep their
// identity and update their text through reactive bindings.
type transcriptRow struct {
	Key    string
	Kind   string // loading | load-error | chat | stream | failed | queued | hint
	Chat   chatItem
	Stream streamRowKey
	Queued queuedItem
}

func transcriptHash(parts ...string) string {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	h := uint64(offset)
	for _, s := range parts {
		for i := range len(s) {
			h ^= uint64(s[i])
			h *= prime
		}
		h ^= 0xff
		h *= prime
	}
	return strconv.FormatUint(h, 36)
}

// chatRowKey keeps the row identity prefix (tests and callers key controls by
// the entry/card identity) and appends a content fingerprint so a rebuilt
// history/card projection replaces the cached row.
func chatRowKey(c chatItem) string {
	fp := transcriptHash(
		c.Key, c.Kind, c.Text, c.Meta, c.Extra, c.Target, c.Command,
		c.Card.Key, c.Card.Kind, c.Card.Status, c.Card.Preview, string(c.Card.Entry),
		strconv.FormatUint(c.Card.Batch, 10), strconv.Itoa(c.Card.Ordinal),
		c.ToolName, c.Args,
	)
	return c.Key + "#" + fp
}

func queuedRowKey(q queuedItem) string {
	fp := transcriptHash(
		q.Key, string(q.Prompt), q.Text, strconv.Itoa(q.Files),
		strconv.Itoa(q.Order), strconv.FormatBool(q.Claimed),
	)
	return q.Key + "#" + fp
}

func failedPreviewVisible(list []session.StreamPreview) bool {
	for _, sp := range list {
		if strings.TrimSpace(sp.Text) != "" {
			return true
		}
	}
	return false
}

// runHintVisible mirrors buildRunHint's visibility condition without the
// per-second activity clock so the rows list only changes on state boundaries.
func runHintVisible(s session.Snapshot) bool {
	switch s.State {
	case session.StateRunning, session.StateWaiting, session.StateStopping:
		return true
	}
	if s.State == session.StateIdle && s.LastRun != nil {
		switch s.LastRun.Outcome {
		case session.RunCompleted, session.RunStopped:
			return true
		}
	}
	return false
}

// buildTranscriptRows projects the session output window into rows. It runs
// inside the MeasuredList item computation (and at initial view build), so
// every signal read here drives the row list; stream row identities come from
// streamKeys, a memo that only notifies when the row keys themselves change,
// so text deltas repair their markdown blocks without rebuilding the list.
func buildTranscriptRows(a *DesktopApp, ctrl *SessionController, streamKeys []streamRowKey) []transcriptRow {
	switch a.LoadStateSig.Get() {
	case "loading":
		return []transcriptRow{{Key: "ld-loading", Kind: "loading"}}
	case "failed":
		return []transcriptRow{{Key: "load-error", Kind: "load-error"}}
	case "":
	default:
		return nil
	}

	chat := orderedTimelineItemsWithReasoning(ctrl.HistSig.Get(), ctrl.CardsSig.Get(), ctrl.ReasoningSig.Get())
	failed := ctrl.FailedSig.Get()
	queued := queuedTranscriptItems(ctrl.HistSig.Get(), ctrl.SnapSig.Get())
	rows := make([]transcriptRow, 0, len(chat)+len(streamKeys)+len(queued)+2)
	for _, c := range chat {
		rows = append(rows, transcriptRow{Key: chatRowKey(c), Kind: "chat", Chat: c})
	}
	for _, id := range streamKeys {
		rows = append(rows, transcriptRow{
			Key:    "stream:" + streamKey(id.Run, id.Turn, id.Attempt, id.Block, id.Kind),
			Kind:   "stream",
			Stream: id,
		})
	}
	if failedPreviewVisible(failed) {
		rows = append(rows, transcriptRow{Key: "failed-preview", Kind: "failed"})
	}
	for _, q := range queued {
		rows = append(rows, transcriptRow{Key: queuedRowKey(q), Kind: "queued", Queued: q})
	}
	if runHintVisible(ctrl.SnapSig.Peek()) {
		rows = append(rows, transcriptRow{Key: "run-hint", Kind: "hint"})
	}
	return rows
}

// buildTranscriptRow builds one row inside the MeasuredList row builder. The
// scroll area spans the session card edges, while every row keeps its content
// centered in the same chat column as the composer card.
func buildTranscriptRow(a *DesktopApp, ctrl *SessionController, row transcriptRow) {
	outer := kui.Row().FillWidth().Justify(kui.JustifyCenter)
	outer.Children(func() {
		col := kui.Column().Width(func() float64 { return chatContentWidth(a) })
		col.Children(func() {
			buildTranscriptRowContent(a, ctrl, row)
		})
	})
}

func buildTranscriptRowContent(a *DesktopApp, ctrl *SessionController, row transcriptRow) {
	switch row.Kind {
	case "loading":
		kui.Text("正在载入会话…").FontSize(a.fs(FontXS)).
			Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }).Key("ld-loading")
	case "load-error":
		buildLoadErrorCard(a)
	case "chat":
		c := row.Chat
		switch c.Kind {
		case "tool":
			buildToolCardMeta(a, ctrl, c.Card, c.ToolName, c.Args)
		case "toolgroup":
			buildToolGroupNode(a, ctrl, c)
		default:
			buildChatItemNode(a, ctrl, c)
		}
	case "stream":
		buildStreamNode(a, ctrl, row.Stream)
	case "failed":
		buildFailedStreamPreview(a, ctrl)
	case "queued":
		buildQueuedItemNode(a, ctrl, row.Queued)
	case "hint":
		buildRunHint(a, ctrl)
	}
}

func buildLoadErrorCard(a *DesktopApp) {
	card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
		Radius(RadiusItem).PadXY(12, 10).Gap(8).Key("load-error")
	card.Children(func() {
		r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		r.Children(func() {
			t := kui.Text("无法载入会话").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			semibold(t)
			kui.Spacer()
			b := a.secBtn(func() string { return "重试载入" }, "btn-retry-load", func() { a.RetryLoadSessionOnUI() })
			b.PadXY(10, 0)
		})
		kui.Wrap(func() string {
			if e := strings.TrimSpace(a.LoadErrorSig.Get()); e != "" {
				return e
			}
			return "历史记录不连续，无法确认最新消息。请检查本地数据后重试。"
		}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
	})
}

func buildFailedStreamPreview(a *DesktopApp, ctrl *SessionController) {
	box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
		Radius(RadiusItem).PadXY(10, 8).Gap(4).Key("failed-stream-preview")
	box.Children(func() {
		t := kui.Text("未完成预览").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
		medium(t)
		kui.Each(ctrl.FailedSig, func(sp session.StreamPreview) string {
			return streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block, sp.Kind) + "/failed"
		}, func(sp session.StreamPreview) {
			if strings.TrimSpace(sp.Text) == "" {
				return
			}
			block := kui.Column().FillWidth().Gap(1).
				Key("failed-stream-block-" + streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block, sp.Kind))
			block.Children(func() {
				if streamKind(sp.Kind) == "reasoning" {
					kui.Text("思考过程（未完成）").FontSize(a.fs(FontXS)).
						Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					kui.Wrap(sp.Text).FontSize(a.fs(FontSM)).FillWidth().
						Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					return
				}
				kui.Text(sp.Text).FontSize(a.fs(FontMD)).
					Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})
		})
	})
}
