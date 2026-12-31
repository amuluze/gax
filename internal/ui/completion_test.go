package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/model"
	kui "github.com/amuluze/kite/ui"
)

func TestSlashCompletionItemsFiltering(t *testing.T) {
	cmds := []extension.Command{{Name: "status", Description: "查看状态"}, {Name: "commit", Description: "提交"}}
	skills := []extension.SkillMeta{{Name: "code-review", Description: "审查", Source: "project"}}
	if got := slashCompletionItems("hello", cmds, skills); len(got) != 0 {
		t.Fatalf("non-slash draft suggestions = %+v", got)
	}
	if got := slashCompletionItems("/status arg", cmds, skills); len(got) != 0 {
		t.Fatalf("argument draft suggestions = %+v", got)
	}
	if got := slashCompletionItems("/sta", cmds, skills); len(got) != 1 || got[0].Key != "cmd:status" || got[0].Insert != "/status " {
		t.Fatalf("command prefix suggestions = %+v", got)
	}
	if got := slashCompletionItems("/SKILL:co", cmds, skills); len(got) != 1 || got[0].Key != "skill:code-review" ||
		got[0].Label != "/skill:code-review" || got[0].Insert != "/skill:code-review " {
		t.Fatalf("case-insensitive skill suggestions = %+v", got)
	}
	if got := slashCompletionItems("/", cmds, skills); len(got) != 3 {
		t.Fatalf("bare slash suggestions = %+v", got)
	}
	var many []extension.Command
	for i := 0; i < 12; i++ {
		many = append(many, extension.Command{Name: "c" + string(rune('a'+i))})
	}
	if got := slashCompletionItems("/", many, nil); len(got) != 8 {
		t.Fatalf("suggestion cap = %d, want 8", len(got))
	}
}

func TestComposerSlashCompletionKeyboardClickAndDismiss(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	ctx := context.Background()
	v, err := r.Providers().Reload(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := r.Providers().SaveProvider(ctx, model.ProviderSpec{ID: "fake", Name: "Fake", APIType: "demo"}, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = r.Providers().SaveModel(ctx, "fake", model.ModelSpec{ModelID: "m1", Name: "m1", ContextWindow: 128000, MaxOutput: 4096}, rev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Providers().SetDefaultModel(ctx, model.ModelRef{Provider: "fake", Model: "m1"}, rev); err != nil {
		t.Fatal(err)
	}
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{
			DataDir:    dataDir,
			InitialCWD: t.TempDir(),
			Commands: []extension.Command{
				{Name: "status", Description: "查看状态"},
				{Name: "commit", Description: "提交"},
			},
			SkillMetas: []extension.SkillMeta{{Name: "code-review", Description: "审查", Source: "project"}},
		})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "new chat page with completion", func() bool {
		return app != nil && app.WorkspacesLoadedSig.Peek() && len(app.WorkspacesSig.Peek()) > 0 &&
			tester.FindKey("btn-new-chat-attach-image") != nil
	})

	app.NewChatDraftSig.Set("/")
	tester.Pump()
	if tester.FindKey("new-chat-completion") == nil {
		t.Fatal("new-chat slash completion list not shown")
	}
	if !tester.HasText("/status") || !tester.HasText("/skill:code-review") {
		t.Fatalf("completion labels missing: %v", tester.Texts())
	}
	if !tester.ClickKey("composer-input") {
		t.Fatal("composer-input not focusable")
	}
	tester.Press("Down")
	tester.Press("Down")
	tester.Press("Enter")
	if got := app.NewChatDraftSig.Peek(); got != "/skill:code-review " {
		t.Fatalf("keyboard completion draft = %q", got)
	}
	if tester.FindKey("new-chat-completion") != nil {
		t.Fatal("completion stayed open after inserting trailing space")
	}

	app.NewChatDraftSig.Set("/com")
	tester.Pump()
	if !tester.ClickKey("new-chat-completion-cmd:commit") {
		t.Fatal("completion row not clickable")
	}
	if got := app.NewChatDraftSig.Peek(); got != "/commit " {
		t.Fatalf("click completion draft = %q, want /commit ", got)
	}
	if got := tester.FocusedKey(); got != "composer-input" {
		t.Fatalf("click completion focus = %q, want composer-input", got)
	}

	// Escape dismisses until the draft leaves the suppressed prefix.
	app.NewChatDraftSig.Set("/s")
	tester.Pump()
	if !tester.ClickKey("composer-input") {
		t.Fatal("composer-input not focusable for Escape")
	}
	tester.Press("Escape")
	if tester.FindKey("new-chat-completion") != nil {
		t.Fatal("Escape did not dismiss completion")
	}
	tester.Type("t")
	if got := app.NewChatDraftSig.Peek(); got != "/st" {
		t.Fatalf("typed draft = %q", got)
	}
	if tester.FindKey("new-chat-completion") != nil {
		t.Fatal("completion reopened while draft stayed under dismissed prefix")
	}
	app.NewChatDraftSig.Set("/")
	tester.Pump()
	if tester.FindKey("new-chat-completion") == nil {
		t.Fatal("draft leaving dismissed prefix must reopen completion")
	}

	// Session composer uses the same list and keyboard accept.
	app.NewSession("")
	pumpTesterUntil(t, tester, "session composer for completion", func() bool {
		ctrl := app.ActiveCtrl()
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != "" &&
			tester.FindKey("composer-input") != nil && tester.FindKey("session-completion") == nil
	})
	ctrl := app.ActiveCtrl()
	ctrl.OnDraftEdited("/st")
	tester.Pump()
	if tester.FindKey("session-completion") == nil {
		t.Fatal("session slash completion list not shown")
	}
	if !tester.ClickKey("composer-input") {
		t.Fatal("session composer-input not focusable")
	}
	tester.Press("Enter")
	if got := ctrl.DraftSig.Peek(); got != "/status " {
		t.Fatalf("session completion draft = %q", got)
	}
	app.CloseTab(string(ctrl.Session().ID()), false)
}

func TestFileMentionCompletionItemsAndToken(t *testing.T) {
	files := []string{"app.go", "internal/ui/app.go", "README.md"}
	items := completionItemsForDraft("看看 @app", nil, nil, func(q string) []string {
		if q != "app" {
			t.Fatalf("query = %q, want app", q)
		}
		return files
	})
	if len(items) < 2 || items[0].Key != "file:app.go" || items[0].Detail != "工作区文件" ||
		items[0].Insert != "看看 app.go " || items[1].Key != "file:internal/ui/app.go" {
		t.Fatalf("@file items = %+v", items)
	}
	if got := completionItemsForDraft("plain text", nil, nil, func(string) []string { return files }); got != nil {
		t.Fatalf("non-@ draft items = %+v", got)
	}
	if got := completionItemsForDraft("@app", nil, nil, nil); got != nil {
		t.Fatalf("missing lister items = %+v", got)
	}
	// Slash completion keeps precedence on a leading slash draft.
	slash := completionItemsForDraft("/stat", []extension.Command{{Name: "status"}}, nil, nil)
	if len(slash) != 1 || slash[0].Key != "cmd:status" || slash[0].Insert != "/status " {
		t.Fatalf("slash precedence = %+v", slash)
	}
	// Query with spaces only considers the trailing @ token.
	if q, start, ok := fileCompletionToken("先看 @internal/ui"); !ok || q != "internal/ui" || start != len("先看 ") {
		t.Fatalf("token = %q start=%d ok=%v", q, start, ok)
	}
}

func TestComposerFileMentionCompletion(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	for _, rel := range []string{"alpha.go", "beta.txt", "internal/deep.go"} {
		p := filepath.Join(env.cwd, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env.ctrl.OnDraftEdited("看看 @al")
	pumpTesterUntil(t, env.tester, "@file completion candidate rendered", func() bool {
		return env.tester.FindKey("session-completion-file:alpha.go") != nil
	})
	if !env.tester.HasText("alpha.go") {
		t.Fatalf("@file label missing; texts=%v", env.tester.Texts())
	}
	if !env.tester.ClickKey("session-completion-file:alpha.go") {
		t.Fatal("@file completion candidate not clickable")
	}
	if got := env.ctrl.DraftSig.Peek(); got != "看看 alpha.go " {
		t.Fatalf("@file accepted draft = %q", got)
	}
	if got := env.tester.FocusedKey(); got != "composer-input" {
		t.Fatalf("@file completion focus = %q, want composer-input", got)
	}
	if env.tester.FindKey("session-completion") != nil {
		t.Fatal("@file completion stayed open after path inserted")
	}
}
