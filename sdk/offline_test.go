package sdk_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func TestOfflineSessionK01S1K47K63(t *testing.T) {
	ctx := t.Context()
	rt, err := sdk.New(ctx, sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(context.Background())
	cat, err := rt.Providers().View(ctx)
	if err != nil || cat.DefaultModel != (model.ModelRef{Provider: "demo", Model: "offline"}) {
		t.Fatal(cat, err)
	}
	s, err := rt.Open(ctx, sdk.OpenOptions{CWD: "/logical/not-a-project"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ctl := s.Control()
	input := session.Input{ID: "p1", Route: session.Prompt, Text: "测试离线消息"}
	r, err := ctl.Submit(ctx, input)
	if err != nil || r.Disposition != session.Accepted || r.Outcome != session.OutcomePending || r.InputID == "" {
		t.Fatal(r, err)
	}
	done, err := ctl.WaitRun(ctx, r.Run)
	if err != nil || done.ID != r.Run || done.Outcome != session.RunCompleted {
		t.Fatal(done, err)
	}
	cur, err := ctl.WaitForSettled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.Observer().Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var text strings.Builder
	var outcomes []session.Outcome
	terminals := 0
	for seq := snap.Stamp.At.Seq + 1; seq <= cur.Seq; seq++ {
		e, err := sub.Next(ctx)
		if err != nil || e.Stamp.At.Seq != seq || e.Stamp.At.Instance != cur.Instance {
			t.Fatal(e, err)
		}
		switch p := e.Payload.(type) {
		case session.InputEvent:
			outcomes = append(outcomes, p.Receipt.Outcome)
		case session.RunEvent:
			if p.Result != nil {
				terminals++
				if *p.Result != done {
					t.Fatal(p)
				}
			}
		case session.MessageEvent:
			text.WriteString(p.Fragment)
			if p.Final != nil && p.Final.Role != "assistant" {
				t.Fatal(p)
			}
		case session.SettledEvent:
			if terminals != 1 || p.Cursor != cur || seq != cur.Seq {
				t.Fatal(p)
			}
		}
		if seq == cur.Seq && e.Kind != session.EventSettled {
			t.Fatal(e)
		}
	}
	if !slices.Equal(outcomes, []session.Outcome{session.OutcomePending, session.OutcomeCommitted, session.OutcomeDurable, session.OutcomeDelivered}) || text.String() != "收到："+input.Text {
		t.Fatal(outcomes, text.String())
	}
	snap, page, err := s.Observer().SnapshotPage(ctx, 1)
	if err != nil || snap.State != session.StateIdle || snap.LastRun == nil || *snap.LastRun != done || snap.View != page.View || len(page.Entries) != 1 || page.Entries[0].InputID != r.InputID || page.Next == "" {
		t.Fatal(snap, page, err)
	}
	again, err := ctl.Submit(ctx, input)
	if err != nil || again.Run != r.Run {
		t.Fatal(again, err)
	}
	input.Text += "!"
	if _, err = ctl.Submit(ctx, input); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	r2, err := ctl.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "two"})
	if err != nil || r2.Run == r.Run {
		t.Fatal(r2, err)
	}
	if got, err := ctl.WaitRun(ctx, r.Run); err != nil || got != done {
		t.Fatal(got, err)
	}
	if _, err = ctl.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	tail, err := s.Observer().HistoryPage(ctx, page.Next, 10)
	if err != nil || tail.View != page.View || len(tail.Entries) != 1 || tail.Entries[0].ParentID != page.Entries[0].ID || tail.Entries[0].Children != 0 {
		t.Fatal(tail, err)
	}
	point, err := s.Flush(ctx)
	if err != nil || point.Synced != 4 || point.View.Revision != 4 {
		t.Fatal(point, err)
	}
	if err = s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := rt.List(ctx, sdk.SessionFilter{})
	if err != nil || len(list) != 1 || list[0].EntryCount != 4 || len(rt.OpenSessions()) != 0 {
		t.Fatal(list, err)
	}
	if _, err = ctl.Submit(ctx, input); !errors.Is(err, session.ErrClosed) {
		t.Fatal(err)
	}
}

type forbiddenAuth struct{}

func (forbiddenAuth) Resolve(context.Context, model.TargetDescriptor) (model.Credential, error) {
	panic("offline credential lookup")
}
func TestIsolatedAssemblyK63S9(t *testing.T) {
	mem := journal.NewMemory()
	for _, o := range []sdk.Options{{Store: mem}, {Meta: mem}, {Blobs: mem}, {DataDir: "."}, {ModelsFile: "models.yml"}, {Providers: map[string]model.ProviderBinding{"demo": {}}}, {Auth: forbiddenAuth{}}, {Protocols: []model.ProtocolFactory{{}}}} {
		o.OfflineDemo = true
		if _, err := sdk.New(t.Context(), o); !errors.Is(err, session.ErrUnsupported) {
			t.Fatal(err)
		}
	}
	if _, err := sdk.New(t.Context(), sdk.Options{Store: mem}); !errors.Is(err, session.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestBudgetS5a(t *testing.T) {
	ctx := t.Context()
	rt, err := sdk.New(ctx, sdk.Options{OfflineDemo: true, MaxTokensPerRun: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(context.Background())
	s, err := rt.Open(ctx, sdk.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Control().Submit(ctx, session.Input{ID: "p", Text: "over", Route: session.Prompt})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Control().WaitRun(ctx, r.Run)
	if err != nil || result.Outcome != session.RunFailed || result.Reason != "run_budget" {
		t.Fatal(result, err)
	}
}
