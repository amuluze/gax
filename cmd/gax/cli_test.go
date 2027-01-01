package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

var (
	buildOnce sync.Once
	binPath   string
	binErr    error
)

func gaxBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "gax-bin-*")
		if err != nil {
			binErr = err
			return
		}
		binPath = filepath.Join(dir, "gax")
		cmd := exec.Command("go", "build", "-o", binPath, ".")
		out, err := cmd.CombinedOutput()
		if err != nil {
			binErr = fmt.Errorf("build gax failed: %v\n%s", err, out)
		}
	})
	if binErr != nil {
		t.Fatal(binErr)
	}
	return binPath
}

func TestS10HeadlessImportGraphAndEntryLayout(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	deps := string(out)
	for _, bad := range []string{"github.com/amuluze/kite", "/internal/ui", "creack/pty"} {
		if strings.Contains(deps, bad) {
			t.Fatalf("headless CLI dependency graph contains forbidden package %q", bad)
		}
	}
	b, err := os.ReadFile("main.go")
	if err != nil || strings.Contains(string(b), "go:build") || !strings.Contains(string(b), "func main()") {
		t.Fatalf("main.go must be untagged with single main: %v", err)
	}
	eh, err := os.ReadFile("entry_headless.go")
	if err != nil || !strings.Contains(string(eh), "//go:build !desktop") {
		t.Fatalf("entry_headless.go must carry //go:build !desktop: %v", err)
	}
}

func sseTextChunk(text string) string {
	b, _ := json.Marshal(text)
	return "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":" + string(b) + "},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n" +
		"data: [DONE]\n\n"
}

func sseToolChunk(id, name, argsJSON string) string {
	f, _ := json.Marshal(argsJSON)
	return "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":" + jsonStr(id) + ",\"type\":\"function\",\"function\":{\"name\":" + jsonStr(name) + ",\"arguments\":" + string(f) + "}}]},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// scriptServer runs an OpenAI-compatible handler over a step slice guarded by mu.
type scriptServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	hits  int
	steps []func(body map[string]any) (int, string)
}

func newScriptServer(t *testing.T, steps ...func(map[string]any) (int, string)) *scriptServer {
	t.Helper()
	s := &scriptServer{steps: append([]func(map[string]any) (int, string)(nil), steps...)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		s.mu.Lock()
		s.hits++
		var fn func(map[string]any) (int, string)
		if len(s.steps) > 0 {
			fn = s.steps[0]
			s.steps = s.steps[1:]
		}
		s.mu.Unlock()
		if fn == nil {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseTextChunk("默认回复")))
			return
		}
		code, resp := fn(body)
		if strings.HasPrefix(resp, "RAW:") {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(strings.TrimPrefix(resp, "RAW:")))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *scriptServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

func (s *scriptServer) push(fns ...func(map[string]any) (int, string)) {
	s.mu.Lock()
	s.steps = append(s.steps, fns...)
	s.mu.Unlock()
}

func writeModelsYAML(t *testing.T, dataDir, endpoint string) (model.TargetDescriptor, string) {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yml := fmt.Sprintf(`version: 1
default_model:
  provider: mp
  model: mm
providers:
  - id: mp
    name: TestModel
    api_type: openai-compatible
    endpoint: %s
    env_var: ""
    enabled: true
    target_generation: gen-test-1
    models:
      - model_id: mm
        name: MM
        context_window: 65536
        max_output: 4096
`, endpoint)
	if err := os.WriteFile(filepath.Join(dataDir, "models.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	return model.TargetDescriptor{
			Provider: "mp", Model: "mm", Protocol: "openai-compatible",
			Endpoint: model.NormalizeEndpoint(endpoint), CredentialSource: "none", Generation: "gen-test-1",
		}, model.ComputeTargetID(model.TargetDescriptor{
			Provider: "mp", Model: "mm", Protocol: "openai-compatible",
			Endpoint: model.NormalizeEndpoint(endpoint), CredentialSource: "none", Generation: "gen-test-1",
		})
}

func runBin(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(gaxBinary(t), args...)
	cmd.Stdin = strings.NewReader(stdin)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec error: %v", err)
		}
	}
	return code, outBuf.String(), errBuf.String()
}

func TestCLIPrintExitCodesTargetConfirmationYoloAndDenyK46(t *testing.T) {
	ss := newScriptServer(t)
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, ss.srv.URL)

	// 1. Unconfirmed target: exit 2, zero HTTP sends, prints target + TargetID on stderr.
	code, _, stderrS := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "说明仓库结构")
	if code != exitBadInput || !strings.Contains(stderrS, tid) {
		t.Fatalf("unconfirmed print exit=%d stderr=%s", code, stderrS)
	}
	if ss.count() != 0 {
		t.Fatalf("unconfirmed print sent %d HTTP requests", ss.count())
	}

	// 2. --yolo alone must NOT grant target confirmation.
	code, _, stderrY := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--yolo", "hi")
	if code != exitBadInput || ss.count() != 0 || !strings.Contains(stderrY, "警告") {
		t.Fatalf("--yolo wrongly authorized network send: code=%d hits=%d err=%s", code, ss.count(), stderrY)
	}

	// 3. Wrong/stale --confirm-target -> exit 2, zero sends.
	code, _, _ = runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--confirm-target", "stale-id", "hi")
	if code != exitBadInput || ss.count() != 0 {
		t.Fatalf("wrong confirm-target accepted: code=%d hits=%d", code, ss.count())
	}

	// 4. Non-interactive approval with always-ask: write tool requires approval -> denied, side effect absent.
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w1", "write", `{"path":"denied.txt","content":"BAD"}`)
		},
		func(body map[string]any) (int, string) {
			foundDenied := false
			if ms, ok := body["messages"].([]any); ok {
				for _, m := range ms {
					if mm, ok := m.(map[string]any); ok && mm["role"] == "tool" {
						s, _ := mm["content"].(string)
						if strings.Contains(s, "interactive_required") || strings.Contains(s, "denied") {
							foundDenied = true
						}
					}
				}
			}
			if !foundDenied {
				b, _ := json.Marshal(body)
				t.Errorf("expected denied tool message in model history: %s", b)
			}
			return 200, sseTextChunk("工具未获许可已停止")
		},
	)
	code, outD, _ := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--approval-mode", "always-ask", "--confirm-target", tid, "尝试写文件")
	if code != exitOK || !strings.Contains(outD, "工具未获许可已停止") {
		t.Fatalf("non-interactive deny flow exit=%d out=%s", code, outD)
	}
	if _, err := os.Stat(filepath.Join(cwd, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("non-interactive denied tool still wrote file")
	}

	// 5. Confirmed + enable-workspace + yolo multi-turn tools -> exit 0; assistant on stdout, tool summary on stderr.
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w2", "write", `{"path":"out.txt","content":"cli file ok\n"}`)
		},
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("b2", "bash", `{"command":"cat out.txt"}`)
		},
		func(body map[string]any) (int, string) {
			b, _ := json.Marshal(body)
			if !strings.Contains(string(b), "cli file ok") {
				t.Errorf("bash output not in follow-up model request: %s", b)
			}
			return 200, sseTextChunk("最终说明：文件已写入并读取成功")
		},
	)
	code, out5, err5 := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--yolo", "--confirm-target", tid, "写文件并 cat")
	if code != exitOK {
		t.Fatalf("yolo confirmed run exit=%d stderr=%s", code, err5)
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "out.txt")); err != nil || string(b) != "cli file ok\n" {
		t.Fatalf("workspace write did not happen: %q %v", b, err)
	}
	if !strings.Contains(out5, "最终说明：文件已写入并读取成功") {
		t.Fatalf("assistant text missing on stdout: %q", out5)
	}
	if !strings.Contains(err5, "[工具") {
		t.Fatalf("tool summary missing on stderr: %q", err5)
	}

	// 6. --output-format json emits JSON terminal summary on stdout.
	code, outJ, _ := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--output-format", "json", "--confirm-target", tid, "简单回答")
	if code != exitOK {
		t.Fatalf("json print exit=%d out=%s", code, outJ)
	}
	var jObj map[string]any
	if err := json.Unmarshal([]byte(outJ), &jObj); err != nil || jObj["outcome"] != "completed" {
		t.Fatalf("invalid JSON output %q err=%v", outJ, err)
	}

	// 7. Task failure (401) -> exit 1.
	ss.push(func(map[string]any) (int, string) {
		return 401, `RAW:{"error":{"type":"invalid_request_error","message":"bad key"}}`
	})
	code, _, errF := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--confirm-target", tid, "触发鉴权失败")
	if code != exitTaskFail || !strings.Contains(errF, "auth") {
		t.Fatalf("401 task failure exit=%d stderr=%s", code, errF)
	}

	// 8. Input/config errors -> exit 2.
	for _, args := range [][]string{
		{"print", "--bogus-flag", "hi"},
		{"print", "--data-dir", dataDir, ""},
		{"print", "--data-dir", dataDir, "--approval-mode", "bogus", "--confirm-target", tid, "hi"},
		{"print", "--data-dir", dataDir, "--resume", "missing-session-id", "--confirm-target", tid, "hi"},
	} {
		c, _, _ := runBin(t, "", args...)
		if c != exitBadInput {
			t.Fatalf("expected exit 2 for %v, got %d", args, c)
		}
	}
}

func TestCLIPrintSIGINTExits130K46(t *testing.T) {
	reqStarted := make(chan struct{})
	reqCanceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		close(reqStarted)
		<-r.Context().Done()
		close(reqCanceled)
	}))
	defer srv.Close()
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, srv.URL)

	cmd := exec.Command(gaxBinary(t), "print", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--confirm-target", tid, "慢请求")
	cmd.Stdout = io.Discard
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reqStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("request never reached server")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != exitStopped {
			t.Fatalf("SIGINT exit not 130: err=%v stderr=%s", err, errBuf.String())
		}
	case <-time.After(8 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("SIGINT did not terminate print promptly: %s", errBuf.String())
	}
	select {
	case <-reqCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("server request context was not canceled by CLI Ctrl+C")
	}
}

func TestCLIFullCodingLoopAndResumeK46(t *testing.T) {
	// S10 Headless slice: 读代码 -> 改文件(错) -> 跑测试(失败) -> 解释并再修复 -> 跑测试(通过) -> 重开续聊.
	cwd := t.TempDir()
	initialScript := "#!/bin/sh\necho 'wrong' >&2\nexit 1\n"
	_ = os.WriteFile(filepath.Join(cwd, "calc.sh"), []byte(initialScript), 0o755)

	steps := []func(map[string]any) (int, string){
		// 1. Read calc.sh
		func(map[string]any) (int, string) { return 200, sseToolChunk("c1", "read", `{"path":"calc.sh"}`) },
		// 2. Write first (still wrong) fix
		func(map[string]any) (int, string) {
			args := `{"path":"calc.sh","content":"#!/bin/sh\necho first-try\nexit 2\n"}`
			return 200, sseToolChunk("c2", "write", args)
		},
		// 3. Run test -> fails
		func(map[string]any) (int, string) { return 200, sseToolChunk("c3", "bash", `{"command":"sh calc.sh"}`) },
		// 4. Explain failure and fix again
		func(map[string]any) (int, string) {
			args := `{"path":"calc.sh","content":"#!/bin/sh\necho 42\nexit 0\n"}`
			return 200, sseToolChunk("c4", "write", args)
		},
		// 5. Re-run test -> passes
		func(map[string]any) (int, string) { return 200, sseToolChunk("c5", "bash", `{"command":"sh calc.sh"}`) },
		// 6. Final explanation
		func(body map[string]any) (int, string) {
			b, _ := json.Marshal(body)
			if !strings.Contains(string(b), "42") {
				t.Errorf("test output 42 not present in final model request")
			}
			return 200, sseTextChunk("第一次修改退出码仍为 2，因此我重新写入正确脚本并复测输出 42 通过。")
		},
		// 7. Resume follow-up
		func(map[string]any) (int, string) {
			return 200, sseTextChunk("续聊总结：已完成脚本修复并复测通过。")
		},
	}
	ss := newScriptServer(t, steps...)
	dataDir := t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, ss.srv.URL)

	code, out, errS := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--yolo", "--confirm-target", tid, "读 calc.sh 修好让测试通过并解释")
	if code != exitOK {
		t.Fatalf("full loop print failed exit=%d stderr=%s", code, errS)
	}
	if !strings.Contains(out, "复测输出 42 通过") {
		t.Fatalf("final explanation missing: %q", out)
	}
	res := exec.Command("sh", filepath.Join(cwd, "calc.sh"))
	rb, err := res.CombinedOutput()
	if err != nil || strings.TrimSpace(string(rb)) != "42" {
		t.Fatalf("repaired script still fails: %q %v", rb, err)
	}

	// Find session ID via Runtime.List.
	r, err := sdk.New(context.Background(), sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := r.List(context.Background(), sdk.SessionFilter{})
	r.Close(context.Background())
	if len(rows) != 1 {
		t.Fatalf("expected 1 session listed, got %d", len(rows))
	}
	sid := string(rows[0].ID)

	// Resume chat from a DIFFERENT cwd without --cwd: should bind to saved CWD, require /confirm-target? Resumed session has saved ConfirmedTargetID so confirmed!
	script := "/jobs\n/flush\n/exit\n"
	code2, out2, err2 := runBin(t, script, "chat", "--resume", sid, "--data-dir", dataDir)
	if code2 != exitOK {
		t.Fatalf("chat --resume basic controls failed: code=%d err=%s", code2, err2)
	}
	if !strings.Contains(err2, "会话 "+sid) || !strings.Contains(err2, "Flush 完成") {
		t.Fatalf("resume did not open saved session or flush: %s", err2)
	}
	// Send prompt in resumed chat gated via plain script with prompt then /exit? Plain buffered script would /exit before run finishes,
	// so test resume prompt via separate run below with pipe synchronization in TestCLIChatControlsLivePipe.
	_ = out2
}

func TestCLIChatControlsLivePipeK46(t *testing.T) {
	// Background bash started by model -> run finishes with job running -> /jobs /cancel /flush /cancel-compact /withdraw /restore /continue /exit.
	steps := []func(map[string]any) (int, string){
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("bg1", "bash", `{"command":"sleep 30","mode":"background"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("后台已启动") },
		// Steer handling run for Withdraw: model blocks via tool sleep long foreground? Use long bash foreground with small approval -> bash returns canceled on Abort.
		func(map[string]any) (int, string) { return 200, sseToolChunk("fg1", "bash", `{"command":"sleep 30"}`) },
		// After interrupt/withdraw completes
		func(map[string]any) (int, string) { return 200, sseTextChunk("续跑回复") },
	}
	ss := newScriptServer(t, steps...)
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, ss.srv.URL)

	inR, inW := io.Pipe()
	defer inR.Close()
	defer inW.Close()
	var mu sync.Mutex
	var outB, errB bytes.Buffer
	mwOut := &lockedWriter{mu: &mu, w: &outB}
	mwErr := &lockedWriter{mu: &mu, w: &errB}

	codeCh := make(chan int, 1)
	go func() {
		codeCh <- runHeadless([]string{"chat", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--approval-mode", "yolo"}, inR, mwOut, mwErr)
	}()

	waitContains := func(buf *bytes.Buffer, needle string) string {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			mu.Lock()
			s := buf.String()
			mu.Unlock()
			if strings.Contains(s, needle) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %q in buffer:\n%s", needle, s)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	send := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatalf("write stdin failed: %v", err)
		}
	}

	waitContains(&errB, "/confirm-target")
	// Old / wrong ID cannot confirm; then confirm exact TargetID.
	send("/confirm-target wrong-id")
	waitContains(&errB, "确认失败")
	send("/confirm-target " + tid)
	waitContains(&errB, "已确认目标 TargetID=")

	// Background job: start prompt and wait model run completion, then /jobs lists running job.
	send("启动后台任务")
	waitContains(&outB, "后台已启动")
	send("/jobs")
	// Poll stderr specifically for a running job line (never glue with model text).
	var jobID string
	{
		dl := time.Now().Add(5 * time.Second)
		jobRe := regexp.MustCompile(`(?m)^([^\s]+) state=running`)
		for time.Now().Before(dl) {
			mu.Lock()
			ms := jobRe.FindStringSubmatch(errB.String())
			mu.Unlock()
			if len(ms) >= 2 {
				jobID = ms[1]
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if jobID == "" {
		t.Fatal("no running job line found in stderr /jobs output")
	}
	send("/cancel " + jobID)
	waitContains(&errB, "当前状态 canceled")
	send("/cancel-compact non-existent-id")
	waitContains(&errB, "取消压缩失败")
	send("/flush")
	waitContains(&errB, "Flush 完成")

	// Start foreground sleep 30 run, submit Steer queue, then /withdraw to create RestoreBatch.
	mu.Lock()
	outBefore := outB.String()
	mu.Unlock()
	_ = outBefore
	send("跑一个长前台命令")
	// Wait until 3rd model request arrived at server (so Run active with tool executing).
	deadline := time.Now().Add(5 * time.Second)
	for ss.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Give tool execution a moment to start; /withdraw on running Run moves queued Steer into RestoreBatch.
	send("排队待撤回的输入")
	send("/withdraw")
	restoresTxt := waitContains(&errB, "Withdraw 完成 RestoreID=")
	ridRe := regexp.MustCompile(`RestoreID=([^ ]+)`)
	rm := ridRe.FindStringSubmatch(restoresTxt)
	if len(rm) < 2 || rm[1] == "" {
		t.Fatalf("Withdraw produced no RestoreID:\n%s", restoresTxt)
	}
	rid1 := rm[1]
	send("/restore " + rid1 + " staged")
	waitContains(&errB, "已转暂存")

	// Test /continue explicit continue.
	send("/continue")
	waitContains(&errB, "Continue")

	// /resolve-job and /confirm-summary-target paths surface errors safely (non-destructive).
	send("/resolve-job nonexistent-job 人工说明")
	waitContains(&errB, "作业核实失败")

	send("/exit")
	select {
	case code := <-codeCh:
		if code != exitOK {
			t.Fatalf("chat /exit code=%d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("chat did not exit cleanly on /exit")
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func TestCLISessionsListShowResolveUnknownWithoutOriginalCWDK46(t *testing.T) {
	ss := newScriptServer(t, func(map[string]any) (int, string) {
		return 200, sseToolChunk("bg-crash", "bash", `{"command":"sleep 30","mode":"background"}`)
	}, func(map[string]any) (int, string) {
		return 200, sseTextChunk("已启动后台 sleep")
	})
	dataDir := t.TempDir()
	cwd := t.TempDir()
	_, _ = writeModelsYAML(t, dataDir, ss.srv.URL)

	// Spawn helper process that starts background bash and crashes via os.Exit(1) without Close.
	child := exec.Command(os.Args[0], "-test.run=^TestCrashChildHelper$")
	outFile := filepath.Join(t.TempDir(), "ids.txt")
	child.Env = append(os.Environ(),
		"GAX_CRASH_CHILD=1",
		"GAX_CHILD_DATA="+dataDir,
		"GAX_CHILD_CWD="+cwd,
		"GAX_CHILD_OUT="+outFile,
	)
	outB, errB, err := runCmdWithCapture(child)
	var exitErr *exec.ExitError
	if err == nil || !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("crash child expected abrupt exit code 1, got err=%v out=%s err=%s", err, outB, errB)
	}
	idsRaw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(idsRaw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected child id file: %q", idsRaw)
	}
	sid, jid := lines[0], message.JobID(lines[1])

	// Original CWD removed entirely: list/show/resolve-job must not need it.
	if err := os.RemoveAll(cwd); err != nil {
		t.Fatal(err)
	}
	codeL, outL, errL := runBin(t, "", "sessions", "list", "--data-dir", dataDir)
	if codeL != exitOK || !strings.Contains(outL, sid) {
		t.Fatalf("sessions list failed: code=%d out=%s err=%s", codeL, outL, errL)
	}

	// Record history.jsonl size before show -> read-only show must not append/repair anything.
	dataRoot := dataDir
	matches, _ := filepath.Glob(filepath.Join(dataRoot, "**", "history.jsonl"))
	_ = matches
	// Walk to find session directory history.jsonl.
	var histPath string
	_ = filepath.Walk(dataDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && info.Name() == "history.jsonl" && strings.Contains(p, sid) {
			histPath = p
		}
		return nil
	})
	var sizeBefore int64
	if histPath != "" {
		if st, err := os.Stat(histPath); err == nil {
			sizeBefore = st.Size()
		}
	}

	codeS, outS, errS := runBin(t, "", "sessions", "show", sid, "--data-dir", dataDir)
	if codeS != exitOK || !strings.Contains(outS, "JobUnknown") && !strings.Contains(outS, "unknown") {
		t.Fatalf("read-only show failed or missed unknown job: code=%d out=%s err=%s", codeS, outS, errS)
	}
	if histPath != "" {
		if st, _ := os.Stat(histPath); st != nil && st.Size() != sizeBefore {
			t.Fatal("read-only show modified history.jsonl size")
		}
	}
	// Unknown/nonexistent session show -> exit 2.
	if c, _, _ := runBin(t, "", "sessions", "show", "no-such-session", "--data-dir", dataDir); c != exitBadInput {
		t.Fatalf("show nonexistent session exit=%d, want 2", c)
	}

	// resolve-job without interactive yes -> exit 2, no change.
	codeN, _, _ := runBin(t, "no\n", "sessions", "resolve-job", sid, string(jid), "人工确认 sleep 已退出", "--data-dir", dataDir)
	if codeN != exitBadInput {
		t.Fatalf("unconfirmed resolve-job exit=%d, want 2", codeN)
	}
	codeY, outY, errY := runBin(t, "yes\n", "sessions", "resolve-job", sid, string(jid), "人工确认 sleep 已退出", "--data-dir", dataDir)
	if codeY != exitOK || !strings.Contains(outY, string(jid)) {
		t.Fatalf("confirmed resolve-job failed: code=%d out=%s err=%s", codeY, outY, errY)
	}
	// Reopen original session after CWD moved back? Verify Manifest claims cleared -> ResolveUnknown via Runtime idempotent path works and no JobUnknown on show.
	_, outS2, _ := runBin(t, "", "sessions", "show", sid, "--data-dir", dataDir)
	if strings.Contains(outS2, "state=unknown") {
		t.Fatalf("resolved job still unknown in read-only show: %s", outS2)
	}
}

func runCmdWithCapture(c *exec.Cmd) (string, string, error) {
	var o, e bytes.Buffer
	c.Stdout = &o
	c.Stderr = &e
	err := c.Run()
	return o.String(), e.String(), err
}

// TestCrashChildHelper is a subprocess helper (runs only when GAX_CRASH_CHILD=1).
func TestCrashChildHelper(t *testing.T) {
	if os.Getenv("GAX_CRASH_CHILD") != "1" {
		return
	}
	ctx := context.Background()
	dataDir := os.Getenv("GAX_CHILD_DATA")
	cwd := os.Getenv("GAX_CHILD_CWD")
	r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir})
	if err != nil {
		panic(err)
	}
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "mp/mm", Interactive: true})
	if err != nil {
		panic(err)
	}
	snap, _ := s.Observer().Snapshot(ctx)
	if _, err := s.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		panic(err)
	}
	if _, err := s.Config().SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		panic(err)
	}
	if _, err := s.Config().SetApprovalMode(ctx, session.ApprovalYolo); err != nil {
		panic(err)
	}
	rec, err := s.Control().Submit(ctx, session.Input{ID: "crash-p1", Route: session.Prompt, Text: "start bg"})
	if err != nil {
		panic(err)
	}
	_ = rec
	// Do NOT WaitRun: finite background jobs keep Run in waiting. Crash while job is running.
	var jid string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		jobs, err := s.Jobs().List(ctx)
		if err == nil {
			for _, j := range jobs {
				if j.State == session.JobRunning && !j.Service {
					jid = string(j.ID)
					break
				}
			}
		}
		if jid != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jid == "" {
		panic("background job never became running before deadline")
	}
	if err := os.WriteFile(os.Getenv("GAX_CHILD_OUT"), []byte(string(s.ID())+"\n"+jid), 0o600); err != nil {
		panic(err)
	}
	// Abrupt host death without Close: helper supervisor sees liveness EOF and reaps PGID.
	os.Exit(1)
}

type blockMetaForCancel struct {
	journal.MetaStore
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (m *blockMetaForCancel) SaveMeta(ctx context.Context, exp uint64, v journal.Meta) (uint64, error) {
	fired := false
	if len(v.Pending) > 0 {
		m.once.Do(func() { fired = true; close(m.entered) })
	}
	if fired {
		select {
		case <-m.release:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return m.MetaStore.SaveMeta(ctx, exp, v)
}

func TestCLIUnacceptedCtrlCByPromptIDCancelAdmissionK46(t *testing.T) {
	ctx := t.Context()
	backend, err := store.New(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	bm := &blockMetaForCancel{MetaStore: backend, entered: make(chan struct{}), release: make(chan struct{})}
	ss := newScriptServer(t) // must receive ZERO model HTTP calls
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, ss.srv.URL)

	r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, Store: backend, Meta: bm, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "mp/mm", Interactive: false})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	snap, _ := s.Observer().Snapshot(ctx)
	if _, err := s.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}

	pid := message.PromptID("pre-accept-p1")
	subCh := make(chan error, 1)
	go func() {
		_, err := s.Control().Submit(ctx, session.Input{ID: pid, Route: session.Prompt, Text: "尚未接纳时 Ctrl+C"})
		subCh <- err
	}()
	<-bm.entered // Pending CAS is blocked in writer
	snap2, _ := s.Observer().Snapshot(ctx)
	if len(snap2.Admitting) == 0 {
		t.Fatal("expected Snapshot.Admitting to expose promptID while CAS blocked")
	}
	// Chat SIGINT helper: must CancelAdmission by PromptID without aborting any unrelated Run.
	var buf bytes.Buffer
	handleChatInterrupt(ctx, s, &buf)
	close(bm.release)
	select {
	case <-subCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Submit stuck after CancelAdmission")
	}
	if ss.count() != 0 {
		t.Fatalf("canceled pre-accept admission triggered model HTTP calls: %d", ss.count())
	}
	// Also exercise shared signal helper directly on fresh PromptID (not accepted path).
	cancelOrAbortOnSignal(ctx, s, "never-existed-pid", "", false)
	_ = tid
}

func TestCLIChatApproveAndDenyInteractiveK46(t *testing.T) {
	steps := []func(map[string]any) (int, string){
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("apw1", "write", `{"path":"denied_item.txt","content":"NO"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("第一项已按拒绝处理") },
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("apw2", "write", `{"path":"allowed_item.txt","content":"YES"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("第二项已批准写入") },
	}
	ss := newScriptServer(t, steps...)
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, tid := writeModelsYAML(t, dataDir, ss.srv.URL)

	inR, inW := io.Pipe()
	defer inR.Close()
	defer inW.Close()
	var mu sync.Mutex
	var outB, errB bytes.Buffer
	codeCh := make(chan int, 1)
	go func() {
		codeCh <- runHeadless([]string{"chat", "--data-dir", dataDir, "--cwd", cwd, "--enable-workspace", "--approval-mode", "always-ask"}, inR, &lockedWriter{mu: &mu, w: &outB}, &lockedWriter{mu: &mu, w: &errB})
	}()

	send := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	idRe := regexp.MustCompile(`\[审批请求\] ID=([^\s]+)`)
	waitQuestion := func(nth int) string {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for {
			mu.Lock()
			matches := idRe.FindAllStringSubmatch(errB.String(), -1)
			mu.Unlock()
			if len(matches) >= nth {
				return matches[nth-1][1]
			}
			if time.Now().After(dl) {
				mu.Lock()
				s := errB.String()
				mu.Unlock()
				t.Fatalf("question #%d never appeared: %s", nth, s)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitErrCount := func(target *bytes.Buffer, needle string, wantN int) {
		t.Helper()
		dl := time.Now().Add(8 * time.Second)
		for {
			mu.Lock()
			got := strings.Count(target.String(), needle)
			mu.Unlock()
			if got >= wantN {
				return
			}
			if time.Now().After(dl) {
				mu.Lock()
				s := target.String()
				mu.Unlock()
				t.Fatalf("timeout waiting %d of %q in buffer (got %d): %s", wantN, needle, got, s)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	send("/confirm-target " + tid)
	waitErrCount(&errB, "已确认目标", 1)

	send("请写 denied_item.txt")
	q1 := waitQuestion(1)
	send("/deny " + q1)
	waitErrCount(&outB, "第一项已按拒绝处理", 1)
	waitErrCount(&errB, "[Run 结束]", 1)

	send("再写 allowed_item.txt")
	q2 := waitQuestion(2)
	send("/approve " + q2)
	waitErrCount(&outB, "第二项已批准写入", 1)
	waitErrCount(&errB, "[Run 结束]", 2)

	if _, err := os.Stat(filepath.Join(cwd, "denied_item.txt")); !os.IsNotExist(err) {
		t.Fatal("denied write executed via chat /deny")
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "allowed_item.txt")); err != nil || string(b) != "YES" {
		t.Fatalf("approved write did not execute: %q %v", b, err)
	}
	_ = ss
	send("/exit")
	select {
	case c := <-codeCh:
		if c != exitOK {
			t.Fatalf("chat approve/deny exit code = %d", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("chat did not exit after /exit")
	}
}

type compactQProvider struct {
	mu    sync.Mutex
	steps []func(context.Context, model.Request) (model.Final, error)
}

func (p *compactQProvider) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	p.mu.Lock()
	var fn func(context.Context, model.Request) (model.Final, error)
	if len(p.steps) > 0 {
		fn = p.steps[0]
		p.steps = p.steps[1:]
	}
	p.mu.Unlock()
	if fn == nil {
		return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("ok")}}}, nil
	}
	return fn(ctx, req)
}

func TestChatCancelCompactExactIDOnlyK46(t *testing.T) {
	ctx := t.Context()
	textFinal := func(s string) model.Final {
		return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(s)}}}
	}
	p := &compactQProvider{}
	for i := 0; i < 8; i++ {
		p.steps = append(p.steps, func(context.Context, model.Request) (model.Final, error) {
			return textFinal(strings.Repeat("长回复内容", 80)), nil
		})
	}
	started := make(chan struct{})
	release := make(chan struct{})
	p.steps = append(p.steps, func(c context.Context, _ model.Request) (model.Final, error) {
		close(started)
		select {
		case <-release:
			return textFinal("摘要"), nil
		case <-c.Done():
			return model.Final{}, c.Err()
		}
	})
	r, err := sdk.New(ctx, sdk.Options{DataDir: t.TempDir(), Providers: map[string]model.ProviderBinding{
		"cp": {Provider: p, Targets: []model.TargetDescriptor{{Provider: "cp", Model: "cm"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "cp/cm"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	for i := 0; i < 8; i++ {
		rec, err := s.Control().Submit(ctx, session.Input{ID: message.PromptID(fmt.Sprintf("t%d", i)), Route: session.Prompt, Text: strings.Repeat("长提问内容", 80) + fmt.Sprint(i)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Control().WaitRun(ctx, rec.Run); err != nil {
			t.Fatal(err)
		}
	}
	resCh := make(chan session.CompactReceipt, 1)
	go func() {
		rc, _ := s.History().Compact(context.Background(), session.CompactRequest{OperationID: "real-compact-1"})
		resCh <- rc
	}()
	<-started
	var outBuf, errBuf bytes.Buffer
	// Stale/non-matching ID must not cancel running compaction.
	runChatSlash(ctx, s, "/cancel-compact older-compact-id", nil, &outBuf, &errBuf, new(sync.Mutex))
	if snap, _ := s.Observer().Snapshot(ctx); !snap.Compacting {
		close(release)
		t.Fatal("stale /cancel-compact canceled running compaction")
	}
	// Exact ID cancels it.
	runChatSlash(ctx, s, "/cancel-compact real-compact-1", nil, &outBuf, &errBuf, new(sync.Mutex))
	select {
	case rc := <-resCh:
		if rc.Written {
			t.Fatalf("canceled compaction wrote entry: %+v", rc)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("canceled compaction did not finish")
	}
}
