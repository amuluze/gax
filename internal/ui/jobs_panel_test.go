package ui

import (
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestJobsPanelCardStyleAndReactiveState(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	jid := message.JobID("job-visual-1")
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: jid, State: session.JobRunning, Command: "go test ./...", StartedAt: time.Now()},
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

	// State updates must refresh the card in place (chip and cancel action).
	env.ctrl.JobsSig.Set([]session.JobSummary{
		{ID: jid, State: session.JobCompleted, Command: "go test ./...", StartedAt: time.Now()},
	})
	env.tester.Pump()
	if !env.tester.HasTextContaining("完成") {
		t.Fatalf("completed chip missing: %v", env.tester.Texts())
	}
	if env.tester.FindKey("cancel-job-job-visual-1") != nil {
		t.Fatal("cancel action remained after job completed")
	}

	// Output block wraps and stays bounded inside the card.
	env.ctrl.JobOutSig.Set(map[message.JobID]string{
		jid: "ok line 1\nok line 2\nok line 3",
	})
	env.tester.Pump()
	if !env.tester.HasTextContaining("ok line 1") || !env.tester.HasTextContaining("ok line 3") {
		t.Fatalf("job output missing: %v", env.tester.Texts())
	}

	// Unknown job uses the warning card with the verification action.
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

	// Service group renders its own card and explanatory hint.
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
}
