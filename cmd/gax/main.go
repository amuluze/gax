// gax 是 axiom 的 Go+Viva 重写：本入口提供 headless CLI（REPL 与一次性
// prompt）与窗口模式（Phase 0 内窗口模式进入 internal/ui）。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/canvas"
	"github.com/amu/gax/internal/provider"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/internal/tool"
	"github.com/amu/gax/internal/ui"
	"github.com/amu/gax/internal/workspace"
)

func main() {
	var (
		workspaceDir = flag.String("workspace", "", "授权工作区目录（必填）")
		demo         = flag.Bool("demo", false, "使用确定性 demo transport（不访问网络）")
		providerName = flag.String("provider", "openai", "openai | anthropic | openai-responses")
		model        = flag.String("model", "", "模型名（provider 缺省值兜底）")
		baseURL      = flag.String("base-url", "", "provider API base URL")
		apiKeyEnv    = flag.String("api-key-env", "GAX_API_KEY", "读取 API key 的环境变量名")
		prompt       = flag.String("prompt", "", "一次性执行后退出（headless）")
		headless     = flag.Bool("headless", false, "headless REPL（默认窗口模式）")
		resume       = flag.Bool("resume", false, "恢复最近会话（manifest 校验 + 检查点哈希 + 悬空工具恢复）")
		allowAll     = flag.Bool("allow-all", false, "完全访问：写/bash 自动批准（沙箱仍保留）")
		dataDir      = flag.String("data-dir", "", "数据目录（默认 ~/.gax）")
		axPath       = flag.String("ax", "", "设计稿 .ax 路径（启用画布 rail）")
		profileID    = flag.String("profile", "", "使用已存 provider profile（设置页管理）")
		exportPages  = flag.String("export-pages", "", "把 -ax 全部页渲染为 PNG 到目录（headless 导出后退出）")
		exportTheme  = flag.String("export-theme", "dark", "导出主题：dark | light")
		exportScale  = flag.Float64("export-scale", 1, "导出倍率")
	)
	flag.Parse()
	if *workspaceDir == "" {
		fmt.Fprintln(os.Stderr, "gax: 需要工作区目录")
		flag.Usage()
		os.Exit(2)
	}
	// 画布批量导出（像素评审/回归基线；不进窗口）。
	if *exportPages != "" {
		if *axPath == "" {
			fatal(fmt.Errorf("-export-pages 需要 -ax"))
		}
		doc, err := canvas.LoadCanvasDoc(*axPath)
		if err != nil {
			fatal(err)
		}
		theme := canvas.ThemeDark
		if *exportTheme == "light" {
			theme = canvas.ThemeLight
		}
		if err := os.MkdirAll(*exportPages, 0o755); err != nil {
			fatal(err)
		}
		for i := range doc.Pages() {
			pngData, err := doc.ExportPagePNG(i, theme, *exportScale)
			if err != nil {
				fatal(fmt.Errorf("页 %d(%s): %w", i, doc.PageName(i), err))
			}
			name := filepath.Join(*exportPages, fmt.Sprintf("page-%02d-%s.png", i+1, sanitizeName(doc.PageName(i))))
			if err := os.WriteFile(name, pngData, 0o644); err != nil {
				fatal(err)
			}
		}
		fmt.Printf("已导出 %d 页 → %s（%s ×%g）\n", doc.Pages(), *exportPages, *exportTheme, *exportScale)
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fatal(err)
	}
	data := *dataDir
	if data == "" {
		data = filepath.Join(home, ".gax")
	}

	// 1) 工作区授权（fail-closed 注册表）。
	reg, err := workspace.OpenRegistry(filepath.Join(data, "workspaces.json"))
	if err != nil {
		fatal(err)
	}
	root, err := reg.Authorize(*workspaceDir)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("工作区：%s\n", root.Path)

	// 2) 持久化。
	st, err := store.Open(filepath.Join(data, "gax.db"), filepath.Join(data, "artifacts"))
	if err != nil {
		fatal(err)
	}
	defer st.Close()

	// 3) transport。
	var transport agent.Transport
	var ctxWindow int64 = provider.DefaultContextWindow
	switch {
	case *demo:
		transport = &provider.DemoTransport{Rounds: provider.DefaultDemoScript(), ModelName: "gax-demo"}
		ctxWindow = int64(provider.LookupModelSpec("demo-v1").ContextWindow)
	default:
		// API key 解析链：-api-key-env 指定变量优先，其次标准链。
		var apiKey string
		if os.Getenv(*apiKeyEnv) != "" {
			apiKey = os.Getenv(*apiKeyEnv)
		} else if k, err := provider.RequireAPIKey(); err != nil {
			fatal(err)
		} else {
			apiKey = k
		}
		// -profile：从已存 profiles 取 endpoint/model（profile 解析 fail-closed）。
		if *profileID != "" {
			profilesPath := provider.DefaultProfilesPath()
			binding, berr := provider.FindProfile(profilesPath, *profileID)
			if berr != nil {
				fatal(berr)
			}
			*baseURL = binding.Endpoint
			*model = binding.ModelID
		}
		// 按模型目录覆盖上下文窗口（profile 显式 contextWindow 未来覆盖此值）。
		spec := provider.LookupModelSpec(*model)
		ctxWindow = int64(spec.ContextWindow)
		opts := provider.Options{BaseURL: *baseURL, APIKey: apiKey, Model: *model, MaxOutputTokens: spec.MaxOutput}
		switch *providerName {
		case "openai":
			transport = &provider.OpenAI{Options: opts}
		case "anthropic":
			transport = &provider.Anthropic{Options: opts}
		case "openai-responses":
			transport = &provider.OpenAIResponses{Options: opts}
		default:
			fatal(fmt.Errorf("未知 provider %q", *providerName))
		}
		// 429/5xx/网络瞬态退避重试（流首事件前失败可重放）。
		transport = provider.WithRetries(transport, nil)
	}

	// 4) 工具与审批。
	registry := tool.NewMapRegistry()
	registry.Register(&tool.ReadTool{Root: root})
	registry.Register(&tool.LsTool{Root: root})
	registry.Register(&tool.GrepTool{Root: root})
	registry.Register(&tool.WriteTool{Root: root})
	registry.Register(&tool.BashTool{Root: root})
	registry.Register(&tool.ApplyChangesTool{Root: root})
	// delegate 需要引用 runner，而 runner 需要已含 delegate 的注册表：
	// 用 late-binding 引用打破循环（run 前完成装配）。
	subRef := &runnerRef{}
	registry.Register(&tool.DelegateTool{Runner: subRef})

	var gate agent.ApprovalGate = &tool.CLIApprovalGate{In: os.Stdin, Out: os.Stdout}
	if *allowAll {
		gate = tool.AllowAllGate{}
	}

	// 按模型目录覆盖上下文窗口。
	ctxPolicy := agent.DefaultContextPolicy()
	ctxPolicy.ContextWindow = ctxWindow

	// 5) 模式分派：窗口默认，headless 走 CLI。
	if !*headless && *prompt == "" {
		err := ui.Run(ui.Deps{
			Workspace:      root,
			Registry:       registry,
			Store:          st,
			Transport:      transport,
			Limits:         agent.DefaultLimits(),
			WorkspaceLabel: root.Path,
			ModelLabel:     modelLabel(transport, *model),
			AxPath:         *axPath,
		})
		if err != nil {
			fatal(err)
		}
		return
	}

	runner := &agent.Runner{
		Transport:     transport,
		Tools:         registry,
		Limits:        agent.DefaultLimits(),
		Approvals:     gate,
		ContextPolicy: ctxPolicy,
		Summarizer:    agent.NewTransportSummarizer(transport),
		Externalizer: agent.ExternalizeFunc(func(kind, content string) (*agent.ArtifactRef, error) {
			return st.SaveArtifact(kind, content)
		}),
		Emit: func(e agent.UIEvent) {
			switch e.Type {
			case agent.UITextDelta:
				fmt.Print(e.Delta)
			case agent.UIToolcallStart:
				fmt.Printf("\n[工具] %s\n", e.ToolName)
			}
		},
		Progress: func(p agent.RunProgress) {
			switch p.Kind {
			case "tool_start":
				fmt.Printf("\n[工具] %s …\n", p.ToolName)
			case "compact":
				fmt.Printf("[压缩] %s\n", p.Detail)
			}
		},
	}
	subRef.r = runner

	// 6) 会话与执行。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var sessID string
	var history []agent.Message
	if *resume {
		// 恢复最近会话：fail-closed 校验 manifest / checkpoint 完整性，
		// 悬空工具调用走幂等恢复。
		latest, err := st.ListSessions(1)
		if err != nil || len(latest) == 0 {
			fatal(fmt.Errorf("resume: 没有可恢复的会话: %v", err))
		}
		sessID = latest[0].ID
		saved, ok, err := st.LoadManifest(sessID)
		if err != nil {
			fatal(err)
		}
		if ok {
			cur := store.Manifest{Provider: providerNameOf(transport), Model: *model, Workspace: root.Path}
			if err := store.ValidateManifest(saved, cur); err != nil {
				fatal(fmt.Errorf("resume: 运行态校验失败（用原参数或开新会话）: %w", err))
			}
		}
		history, err = st.ListMessages(sessID)
		if err != nil {
			fatal(err)
		}
		if cpRec, err := st.LatestCheckpoint(sessID); err != nil {
			fatal(err)
		} else if cpRec != nil {
			fmt.Printf("恢复检查点 %s（压缩至 %d tokens）\n", cpRec.ID, cpRec.TokensAfter)
		}
		if pending := agent.DetectPendingToolCalls(history); len(pending) > 0 {
			fmt.Printf("发现 %d 个中断的悬空工具调用，恢复中…\n", len(pending))
			for _, m := range runner.RecoverPendingToolCalls(ctx, sessID, history) {
				history = append(history, m)
				_ = st.AppendMessage(sessID, m)
			}
		}
		fmt.Printf("已恢复会话 %s（%d 条消息）\n", sessID, len(history))
	} else {
		sessID = agent.NewID("sess")
		_ = st.CreateSession(store.Session{
			ID: sessID, Title: firstLine(orDefault(*prompt, "REPL 会话")),
			Workspace: root.Path, Provider: providerNameOf(transport), Model: *model,
		})
		_ = st.SaveManifest(sessID, store.Manifest{
			Provider: providerNameOf(transport), Model: *model, Workspace: root.Path,
			Limits: agent.DefaultLimits(), ContextPolicy: ctxPolicy,
			SavedAt: time.Now(),
		})
		fmt.Printf("会话：%s（数据目录 %s）\n", sessID, data)
	}

	if *prompt != "" {
		history = append(history, mustRunOnce(ctx, runner, st, sessID, *prompt, history)...)
		return
	}
	repl(ctx, runner, st, sessID, history)
}

func modelLabel(t agent.Transport, model string) string {
	name := providerNameOf(t)
	if model != "" {
		return name + " · " + model
	}
	return name
}

// runnerRef 打破 delegate↔runner 装配循环：注册表先建、runner 后建。
type runnerRef struct {
	mu sync.RWMutex
	r  *agent.Runner
}

func (rr *runnerRef) RunSubAgent(ctx context.Context, req agent.SubAgentRequest) (*agent.RunResult, error) {
	rr.mu.RLock()
	defer rr.mu.RUnlock()
	if rr.r == nil {
		return nil, errors.New("runner not assembled yet")
	}
	return rr.r.RunSubAgent(ctx, req)
}

func repl(ctx context.Context, runner *agent.Runner, st *store.Store, sessID string, history []agent.Message) {
	sc := bufio.NewScanner(os.Stdin)
	fmt.Println("输入内容开始对话（Ctrl-D 退出）：")
	for {
		fmt.Print("\n> ")
		if !sc.Scan() {
			return
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		res, err := runTurn(ctx, runner, st, sessID, line, history)
		if err != nil {
			fmt.Fprintf(os.Stderr, "\ngax: %v\n", err)
			continue
		}
		history = append(history, res...)
	}
}

// mustRunOnce 执行一轮；失败即退出（headless 一次性模式）。
func mustRunOnce(ctx context.Context, runner *agent.Runner, st *store.Store, sessID, prompt string, history []agent.Message) []agent.Message {
	res, err := runTurn(ctx, runner, st, sessID, prompt, history)
	if err != nil {
		fatal(err)
	}
	fmt.Println()
	return res
}

// runTurn 执行一轮并持久化本 run 产出的消息；返回供 REPL 串联的历史增量。
func runTurn(ctx context.Context, runner *agent.Runner, st *store.Store, sessID, prompt string, history []agent.Message) ([]agent.Message, error) {
	start := time.Now()
	fmt.Println()
	res, err := runner.Run(ctx, sessID, history, prompt)
	dur := time.Since(start).Round(time.Millisecond)
	if err != nil {
		return nil, err
	}
	for _, m := range res.Messages {
		if err := st.AppendMessage(sessID, m); err != nil {
			return nil, err
		}
	}
	_ = st.TouchSession(sessID, firstLine(prompt))
	fmt.Printf("\n[%s · %d 轮 · %d 工具 · 计费 %d tok]",
		dur, res.Turns, res.ToolCalls, res.Usage.Billable())
	if res.Error != "" {
		fmt.Printf("\n[结束：%s]", res.Error)
	}
	return res.Messages, nil
}

func providerNameOf(t agent.Transport) string {
	switch tt := t.(type) {
	case *provider.OpenAI:
		return "openai"
	case *provider.Anthropic:
		return "anthropic"
	case *provider.DemoTransport:
		if tt.ProviderName != "" {
			return tt.ProviderName
		}
	}
	return "demo"
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i]
		}
	}
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// sanitizeName 文件名净化（页名 → 安全段）。
func sanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, s)
	s = strings.Trim(s, "-")
	if s == "" {
		return "untitled"
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "gax: %v\n", err)
	os.Exit(1)
}
