package catalog

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
)

// TestCatalogCrossProcessHelper is not a standalone test: it runs in child
// processes so models.yml.lock is exercised by independent OS processes rather
// than only by this process's localSem map.
func TestCatalogCrossProcessHelper(t *testing.T) {
	mode := os.Getenv("GAX_CATALOG_HELPER_MODE")
	if mode == "" {
		t.Skip("helper process only")
	}
	path := os.Getenv("GAX_CATALOG_HELPER_PATH")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "hold-lock":
		err := c.WithLock(context.Background(), func() error {
			fmt.Fprintln(os.Stdout, "LOCKED")
			_, _ = bufio.NewReader(os.Stdin).ReadByte()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(os.Stdout, "RELEASED")
	case "save":
		fmt.Fprintln(os.Stdout, "READY")
		_, _ = bufio.NewReader(os.Stdin).ReadByte()
		id := os.Getenv("GAX_CATALOG_HELPER_ID")
		rev, err := c.SaveProvider(context.Background(), model.ProviderSpec{ID: id, Name: id, APIType: "demo"}, 1)
		switch {
		case err == nil:
			fmt.Fprintf(os.Stdout, "RESULT OK %d\n", rev)
		case errors.Is(err, model.ErrCatalogConflict):
			fmt.Fprintln(os.Stdout, "RESULT CONFLICT")
		default:
			t.Fatalf("SaveProvider: %v", err)
		}
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
}

type catalogHelper struct {
	id      string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Reader
	stderr  bytes.Buffer
	done    chan struct{}
	waitErr error
}

func startCatalogHelper(t *testing.T, mode, path, id string) *catalogHelper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCatalogCrossProcessHelper$")
	env := append(os.Environ(),
		"GAX_CATALOG_HELPER_MODE="+mode,
		"GAX_CATALOG_HELPER_PATH="+path,
	)
	if id != "" {
		env = append(env, "GAX_CATALOG_HELPER_ID="+id)
	}
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	h := &catalogHelper{id: id, cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout), done: make(chan struct{})}
	cmd.Stderr = &h.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		h.waitErr = cmd.Wait()
		close(h.done)
	}()
	t.Cleanup(h.stop)
	return h
}

func (h *catalogHelper) readLine(t *testing.T) string {
	t.Helper()
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := h.stdout.ReadString('\n')
		ch <- result{line: line, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			<-h.done
			t.Fatalf("read helper %s output: %v\nstderr:\n%s", h.id, r.err, h.stderr.String())
		}
		return strings.TrimSpace(r.line)
	case <-time.After(10 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.done
		t.Fatalf("helper %s output timeout\nstderr:\n%s", h.id, h.stderr.String())
		return ""
	}
}

func (h *catalogHelper) wait(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(10 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.done
		t.Fatalf("helper %s did not exit\nstderr:\n%s", h.id, h.stderr.String())
	}
	if h.waitErr != nil {
		t.Fatalf("helper %s exit: %v\nstderr:\n%s", h.id, h.waitErr, h.stderr.String())
	}
}

func (h *catalogHelper) stop() {
	_ = h.stdin.Close()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.done
	}
}

func requireFlockOS(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skipf("models.yml.lock Flock cross-process test is unsupported on %s", runtime.GOOS)
	}
}

func TestCrossProcessModelsFileLock(t *testing.T) {
	requireFlockOS(t)

	t.Run("WithLock excludes another OS process", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "models.yml")
		parent, err := New(Config{Path: path, Protocols: testProtocols()})
		if err != nil {
			t.Fatal(err)
		}
		holder := startCatalogHelper(t, "hold-lock", path, "")
		if line := holder.readLine(t); line != "LOCKED" {
			t.Fatalf("holder lock line = %q, want LOCKED", line)
		}
		if _, err := os.Stat(path + ".lock"); err != nil {
			t.Fatalf("models.yml.lock missing while held: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		lockErr := parent.WithLock(ctx, func() error {
			t.Error("parent acquired models.yml.lock while another OS process held it")
			return nil
		})
		cancel()
		if !errors.Is(lockErr, context.DeadlineExceeded) {
			t.Fatalf("WithLock under cross-process contention = %v, want context.DeadlineExceeded", lockErr)
		}
		_ = holder.stdin.Close()
		if line := holder.readLine(t); line != "RELEASED" {
			t.Fatalf("holder release line = %q, want RELEASED", line)
		}
		holder.wait(t)

		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		if err := parent.WithLock(ctx2, func() error { return nil }); err != nil {
			t.Fatalf("WithLock after holder released: %v", err)
		}
	})

	t.Run("concurrent SaveProvider keeps file intact", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "models.yml")
		a := startCatalogHelper(t, "save", path, "proc-a")
		b := startCatalogHelper(t, "save", path, "proc-b")
		if line := a.readLine(t); line != "READY" {
			t.Fatalf("helper a ready line = %q", line)
		}
		if line := b.readLine(t); line != "READY" {
			t.Fatalf("helper b ready line = %q", line)
		}
		for _, h := range []*catalogHelper{a, b} {
			if _, err := io.WriteString(h.stdin, "g"); err != nil {
				t.Fatalf("release helper %s: %v", h.id, err)
			}
		}
		lines := map[*catalogHelper]string{
			a: a.readLine(t),
			b: b.readLine(t),
		}
		winner, conflicts := "", 0
		for h, line := range lines {
			switch {
			case strings.HasPrefix(line, "RESULT OK "):
				if winner != "" {
					t.Fatalf("both processes reported a successful write: %v", lines)
				}
				winner = h.id
			case line == "RESULT CONFLICT":
				conflicts++
			default:
				t.Fatalf("unexpected helper result %q", line)
			}
		}
		if winner == "" || conflicts != 1 {
			t.Fatalf("want one success and one conflict, got %v", lines)
		}
		_ = a.stdin.Close()
		_ = b.stdin.Close()
		a.wait(t)
		b.wait(t)

		final, err := New(Config{Path: path, Protocols: testProtocols()})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		v, err := final.View(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if v.LoadError != nil {
			t.Fatalf("models.yml corrupted after cross-process race: %+v", v.LoadError)
		}
		if len(v.Providers) != 1 || v.Providers[0].Spec.ID != winner {
			t.Fatalf("final providers = %+v, want only winner %q", v.Providers, winner)
		}
		// A later process/reopen still composes on top of the winner rather than
		// replacing it, and the lock file remains the stable sibling path.
		if _, err := os.Stat(path + ".lock"); err != nil {
			t.Fatalf("models.yml.lock missing after writes: %v", err)
		}
		if _, err := final.SaveProvider(ctx, model.ProviderSpec{ID: "proc-next", Name: "Next", APIType: "demo"}, v.Revision); err != nil {
			t.Fatalf("later SaveProvider failed: %v", err)
		}
		v2, err := final.View(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, p := range v2.Providers {
			ids[p.Spec.ID] = true
		}
		if len(v2.Providers) != 2 || !ids[winner] || !ids["proc-next"] {
			t.Fatalf("later write lost prior winner: %+v", v2.Providers)
		}
	})
}
