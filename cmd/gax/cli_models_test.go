package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCLIChatRejectsOutputFormat pins that chat never silently ignores
// --output-format: JSON exists only for print, so a non-default value is a
// usage error (exit 2) before any session is opened, while the default text
// mode still runs.
func TestCLIChatRejectsOutputFormat(t *testing.T) {
	dataDir := t.TempDir()
	code, _, stderr := runBin(t, "", "chat", "--output-format", "json", "--data-dir", dataDir)
	if code != exitBadInput {
		t.Fatalf("chat --output-format json exit = %d, want %d", code, exitBadInput)
	}
	if !strings.Contains(stderr, "chat 不支持 --output-format") {
		t.Fatalf("stderr must explain the rejection: %q", stderr)
	}
	code, _, stderr = runBin(t, "/exit\n", "chat", "--output-format", "text", "--data-dir", dataDir)
	if code != exitOK {
		t.Fatalf("chat --output-format text exit = %d, want %d (stderr: %q)", code, exitOK, stderr)
	}
}

// TestCLISummaryModelFlagAndConfirm pins that --summary-model reaches the
// session as an independent summary target: the chat banner shows its
// TargetID unconfirmed, and /confirm-summary-target confirms exactly that ID.
func TestCLISummaryModelFlagAndConfirm(t *testing.T) {
	dataDir := t.TempDir()
	srv := newScriptServer(t)
	yml := `version: 1
default_model:
  provider: mp
  model: mm
providers:
  - id: mp
    name: TestModel
    api_type: openai-compatible
    endpoint: ` + srv.srv.URL + `
    env_var: ""
    enabled: true
    target_generation: gen-summary-1
    models:
      - model_id: mm
        name: MM
        context_window: 65536
        max_output: 4096
      - model_id: sm
        name: SM
        context_window: 32768
        max_output: 2048
`
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "models.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runBin(t, "/exit\n", "chat", "--summary-model", "mp/sm", "--data-dir", dataDir)
	if code != exitOK {
		t.Fatalf("chat exit = %d, want %d (stderr: %q)", code, exitOK, stderr)
	}
	m := regexp.MustCompile(`摘要目标：TargetID=(\S+) TargetConfirmed=false`).FindStringSubmatch(stderr)
	if m == nil {
		t.Fatalf("banner must show the unconfirmed summary target: %q", stderr)
	}
	summaryTarget := m[1]
	if strings.Contains(stderr, "TargetID="+summaryTarget+" TargetConfirmed=true") {
		t.Fatalf("summary target must start unconfirmed: %q", stderr)
	}

	code, _, stderr = runBin(t, "/confirm-summary-target "+summaryTarget+"\n/exit\n", "chat", "--summary-model", "mp/sm", "--data-dir", dataDir)
	if code != exitOK {
		t.Fatalf("chat exit = %d, want %d (stderr: %q)", code, exitOK, stderr)
	}
	if !strings.Contains(stderr, "已确认独立摘要目标。") {
		t.Fatalf("summary target confirmation must succeed: %q", stderr)
	}
}

// TestCLIModelsProbe pins `gax models probe <provider/model>`: one JSON object
// with the probed capabilities on stdout, usage/not-found errors on exit 2.
func TestCLIModelsProbe(t *testing.T) {
	dataDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/models/mm" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"mm","context_window":65536,"max_output":4096,"thinking_levels":["low","high"]}`))
	}))
	t.Cleanup(srv.Close)
	writeModelsYAML(t, dataDir, srv.URL)

	code, stdout, stderr := runBin(t, "", "models", "probe", "mp/mm", "--data-dir", dataDir)
	if code != exitOK {
		t.Fatalf("models probe exit = %d, want %d (stderr: %q)", code, exitOK, stderr)
	}
	var caps struct {
		ContextWindow  int      `json:"context_window"`
		MaxOutput      int      `json:"max_output"`
		ThinkingLevels []string `json:"thinking_levels"`
		Source         string   `json:"source"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &caps); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, stdout)
	}
	if caps.ContextWindow != 65536 || caps.MaxOutput != 4096 || caps.Source != "probe" || strings.Join(caps.ThinkingLevels, ",") != "low,high" {
		t.Fatalf("probe capabilities = %+v", caps)
	}

	code, _, stderr = runBin(t, "", "models", "probe", "mp/nope", "--data-dir", dataDir)
	if code != exitBadInput || !strings.Contains(stderr, "无法探测 mp/nope") {
		t.Fatalf("unknown model: exit=%d stderr=%q", code, stderr)
	}
	if code, _, _ = runBin(t, "", "models", "probe", "bogus", "--data-dir", dataDir); code != exitBadInput {
		t.Fatalf("invalid ref exit = %d, want %d", code, exitBadInput)
	}
	if code, _, _ = runBin(t, "", "models", "--data-dir", dataDir); code != exitBadInput {
		t.Fatalf("missing subcommand exit = %d, want %d", code, exitBadInput)
	}
}
