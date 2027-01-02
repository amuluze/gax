package ui

import (
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestJobsPanelShowsActiveAndUnknownThenHidesTerminal(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	jid := message.JobID("job-visual-1")
	now := time.Now()
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: jid, State: session.JobRunning, Command: "go test ./...", StartedAt: now},
	})
	env.tester.Pump()
	if env.tester.FindKey("jobs-group") == nil {
		t.Fatal("background jobs group card missing")
	}
	for _, sub := range []string{"后台作业", "1 项", "go test ./...", "运行中"} {
		if !env.tester.HasTextContaining(sub) {
			t.Fatalf("jobs card missing %q; texts=%v", sub, env.tester.Texts())
		}
	}
	if env.tester.FindKey("cancel-job-job-visual-1") == nil || env.tester.FindKey("job-output-job-visual-1") == nil {
		t.Fatal("running job actions missing")
	}

	// A completed sibling disappears while an active job keeps the panel shown.
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: "job-done", State: session.JobCompleted, Command: "echo done", StartedAt: now},
		{ID: jid, State: session.JobRunning, Command: "go test ./...", StartedAt: now},
	})
	env.tester.Pump()
	if env.tester.HasTextContaining("echo done") || env.tester.FindKey("job-output-job-done") != nil {
		t.Fatalf("completed sibling stayed visible: %v", env.tester.Texts())
	}
	if env.tester.FindKey("jobs-group") == nil || !env.tester.HasTextContaining("1 项") {
		t.Fatalf("active job count should exclude completed sibling: %v", env.tester.Texts())
	}
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: jid, State: session.JobRunning, Command: "go test ./...", StartedAt: now},
	})
	env.tester.Pump()

	// Output block wraps and stays bounded inside the card.
	env.ctrl.JobOutSig.Set(map[message.JobID]string{
		jid: "ok line 1\nok line 2\nok line 3",
	})
	env.tester.Pump()
	if !env.tester.HasTextContaining("ok line 1") || !env.tester.HasTextContaining("ok line 3") {
		t.Fatalf("job output missing: %v", env.tester.Texts())
	}

	// Confirmed terminal states must not stay permanently above the composer.
	for _, st := range []session.JobState{
		session.JobCompleted, session.JobFailed, session.JobCanceled, session.JobResolved,
	} {
		env.ctrl.JobsSig.Set([]session.JobSummary{
			{ID: jid, State: st, Command: "go test ./...", StartedAt: now},
		})
		env.tester.Pump()
		if env.tester.FindKey("jobs-panel") != nil || env.tester.FindKey("jobs-group") != nil {
			t.Fatalf("terminal job %s stayed in jobs panel", st)
		}
		if env.tester.HasTextContaining("go test ./...") || env.tester.FindKey("job-output-"+string(jid)) != nil {
			t.Fatalf("terminal job %s row/action still rendered: %v", st, env.tester.Texts())
		}
	}

	// Unknown job uses the warning card with the verification action until resolved.
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: jid, State: session.JobUnknown, NeedsReview: true, Command: "sleep 30"},
	})
	env.tester.Pump()
	if env.tester.FindKey("job-unknown-job-visual-1") == nil || env.tester.FindKey("resolve-job-job-visual-1") == nil {
		t.Fatal("unknown job verification row missing")
	}
	if !env.tester.HasTextContaining("作业状态未知") {
		t.Fatalf("unknown chip missing: %v", env.tester.Texts())
	}

	// Service group renders its own card and explanatory hint while running.
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: "svc-1", State: session.JobRunning, Service: true, Command: "python -m http.server 8000"},
	})
	env.tester.Pump()
	if env.tester.FindKey("jobs-group-service") == nil {
		t.Fatal("service group card missing")
	}
	if !env.tester.HasTextContaining("并行服务") || !env.tester.HasTextContaining("停止任务不会终止服务") {
		t.Fatalf("service card missing title or hint: %v", env.tester.Texts())
	}

	// A stopped/completed service also disappears instead of lingering.
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: "svc-1", State: session.JobCompleted, Service: true, Command: "python -m http.server 8000"},
	})
	env.tester.Pump()
	if env.tester.FindKey("jobs-panel") != nil || env.tester.FindKey("jobs-group-service") != nil {
		t.Fatal("completed service stayed in jobs panel")
	}
}

func TestJobsPanelHidesJobOnTerminalEvent(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	jid := message.JobID("job-event-1")
	env.ctrl.applyOneEventOnUI(session.Event{
		Kind:    session.EventJobs,
		Payload: session.JobEvent{Job: session.JobSummary{ID: jid, State: session.JobRunning, Command: "go test ./..."}},
	})
	env.tester.Pump()
	if env.tester.FindKey("jobs-group") == nil {
		t.Fatal("running job not shown after jobs event")
	}
	env.ctrl.applyOneEventOnUI(session.Event{
		Kind:    session.EventJobs,
		Payload: session.JobEvent{Job: session.JobSummary{ID: jid, State: session.JobCompleted, Command: "go test ./..."}},
	})
	env.tester.Pump()
	if env.tester.FindKey("jobs-panel") != nil || env.tester.FindKey("jobs-group") != nil {
		t.Fatal("completed job stayed visible after terminal jobs event")
	}
	if env.tester.HasTextContaining("go test ./...") {
		t.Fatalf("completed job command still rendered: %v", env.tester.Texts())
	}
}
