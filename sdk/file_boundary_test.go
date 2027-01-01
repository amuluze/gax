package sdk_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestOfflineDemoMemoryResumeAndExportRejection(t *testing.T) {
	r, err := sdk.New(t.Context(), sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	logicalCWD := filepath.Join(t.TempDir(), "nonexistent-logical", "sub")
	// Do not create logicalCWD; OfflineDemo must never touch disk for it.
	if err := os.RemoveAll(logicalCWD); err != nil {
		t.Fatal(err)
	}
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: logicalCWD})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "m1", "memory message")
	id := s.ID()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	resumed, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: logicalCWD})
	if err != nil {
		t.Fatalf("offline logical CWD resume failed: %v", err)
	}
	target := filepath.Join(t.TempDir(), "forbidden-export")
	if _, err := resumed.History().Export(t.Context(), session.ExportRequest{TargetDir: target}); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("OfflineDemo Export err = %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("OfflineDemo Export created filesystem entry: %v", err)
	}
	_ = resumed.Close(t.Context())
	if err := r.Rebind(t.Context(), id, logicalCWD, filepath.Join(logicalCWD, "..", "other-logical")); err != nil {
		t.Fatalf("OfflineDemo logical Rebind: %v", err)
	}
}

func TestFileSamePathReplacementAndRebindK24K34S11(t *testing.T) {
	dataDir := t.TempDir()
	base := t.TempDir()
	cwd := filepath.Join(base, "workspace")
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "k34", "survives directory replacement")
	id := s.ID()
	_ = s.Close(t.Context())

	// Replace directory at the exact same path with a new inode.
	if err := os.RemoveAll(cwd); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); !errors.Is(err, session.ErrWorkspaceChanged) {
		t.Fatalf("same-path replacement writable Resume err = %v", err)
	}
	ro, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	// Rebind is refused while a ReadOnly handle is open.
	if err := r.Rebind(t.Context(), id, cwd, cwd); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Rebind with open ReadOnly err = %v", err)
	}
	_ = ro.Close(t.Context())
	if err := r.Rebind(t.Context(), id, cwd, cwd); err != nil {
		t.Fatal(err)
	}
	w, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close(t.Context())
}

func TestFileForkVerificationAndBranchAttachmentBlobsK39K53K59(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("branch attachment"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "att-prompt", Route: session.Prompt, Text: "with file", Files: []message.Blob{b}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Control().WaitRun(t.Context(), rec.Run); err != nil {
		t.Fatal(err)
	}
	items := openPages(t, s)
	u := firstRoleEntry(items, "user", 0)
	snap, _ := s.Observer().Snapshot(t.Context())
	forked, err := s.Tree().Fork(t.Context(), &session.Cut{View: snap.View, Entry: items[len(items)-1].ID})
	if err != nil {
		t.Fatal(err)
	}
	fs, _ := forked.Observer().Snapshot(t.Context())
	if fs.Draft.Text != "" || fs.WorkspaceEnabled || fs.Leaf != snap.Leaf {
		t.Fatalf("point fork draft/auth/leaf: %+v", fs)
	}
	branchSess, branchDraft, err := s.Tree().Branch(t.Context(), session.Cut{View: snap.View, Entry: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(branchDraft.Files) != 1 || branchDraft.Files[0].ID != b.ID {
		t.Fatalf("branch candidate attachments %+v", branchDraft)
	}
	stream, err := branchSess.OpenAttachment(t.Context(), branchDraft.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(stream)
	_ = stream.Close()
	if string(data) != "branch attachment" {
		t.Fatalf("branch attachment bytes %q", data)
	}
	_ = branchSess.Close(t.Context())
	_ = forked.Close(t.Context())
	_ = s.Close(t.Context())
}

func TestFileProcessHelper(t *testing.T) {
	mode := os.Getenv("GAX_FILE_HELPER_MODE")
	if mode == "" {
		return
	}
	dataDir := os.Getenv("GAX_FILE_HELPER_DATA")
	cwd := os.Getenv("GAX_FILE_HELPER_CWD")
	r, err := sdk.New(context.Background(), sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	switch mode {
	case "create":
		s, err := r.Open(context.Background(), sdk.OpenOptions{CWD: cwd})
		if err != nil {
			t.Fatal(err)
		}
		promptCompleted(t, s, "child-p1", "written by child process")
		id := s.ID()
		if err := s.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("SESSION_ID=%s\n", string(id))
	case "hold-ro", "hold-writer":
		id := message.SessionID(os.Getenv("GAX_FILE_HELPER_ID"))
		s, err := r.Open(context.Background(), sdk.OpenOptions{Resume: id, CWD: cwd, ReadOnly: mode == "hold-ro"})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("READY")
		_, _ = io.Copy(io.Discard, os.Stdin)
		if err := s.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown helper mode %s", mode)
	}
}

func runHelper(t *testing.T, mode, dataDir, cwd string, extra ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFileProcessHelper$")
	cmd.Env = append(os.Environ(),
		"GAX_FILE_HELPER_MODE="+mode, "GAX_FILE_HELPER_DATA="+dataDir, "GAX_FILE_HELPER_CWD="+cwd,
	)
	cmd.Env = append(cmd.Env, extra...)
	return cmd.CombinedOutput()
}

func startHoldHelper(t *testing.T, mode, dataDir, cwd string, id message.SessionID) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFileProcessHelper$")
	cmd.Env = append(os.Environ(),
		"GAX_FILE_HELPER_MODE="+mode, "GAX_FILE_HELPER_DATA="+dataDir,
		"GAX_FILE_HELPER_CWD="+cwd, "GAX_FILE_HELPER_ID="+string(id),
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "READY" {
		t.Fatalf("helper not ready: %q %v", line, err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd, stdin
}

func stopHoldHelper(t *testing.T, cmd *exec.Cmd, stdin io.WriteCloser) {
	t.Helper()
	_ = stdin.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("helper exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("helper failed to exit after stdin close")
	}
}

func TestFileCrossProcessResumeAndGuards(t *testing.T) {
	if os.Getenv("GAX_FILE_HELPER_MODE") != "" {
		return
	}
	dataDir, cwd := t.TempDir(), t.TempDir()
	out, err := runHelper(t, "create", dataDir, cwd)
	if err != nil {
		t.Fatalf("child create failed: %v\n%s", err, out)
	}
	var id message.SessionID
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "SESSION_ID="); ok {
			id = message.SessionID(v)
			break
		}
	}
	if id == "" {
		t.Fatalf("child session ID missing in output: %s", out)
	}
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if len(openPages(t, s)) != 2 {
		t.Fatal("child entries not durable")
	}
	_ = s.Close(t.Context())

	// Child holds write lease; a different process cannot acquire it.
	wcmd, wstdin := startHoldHelper(t, "hold-writer", dataDir, cwd, id)
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("cross-process writable Resume while writer held err = %v", err)
	}
	stopHoldHelper(t, wcmd, wstdin)

	// Child holds ReadOnly shared guard on an archived session; parent cannot
	// Delete until child exits.
	if err := r.Archive(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	rcmd, rstdin := startHoldHelper(t, "hold-ro", dataDir, cwd, id)
	if err := r.Delete(t.Context(), id); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("cross-process ReadOnly guard did not block Delete: %v", err)
	}
	stopHoldHelper(t, rcmd, rstdin)
	if err := r.Delete(t.Context(), id); err != nil {
		t.Fatalf("Delete after child ReadOnly close: %v", err)
	}
}
