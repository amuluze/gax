package store

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

// TestCrossProcessHelper is not a standalone test: it runs in a child process to
// hold OS flocks without sharing the parent's in-process maps.
func TestCrossProcessHelper(t *testing.T) {
	if os.Getenv("GAX_STORE_HELPER") != "1" {
		t.Skip("helper process only")
	}
	b, err := New(os.Getenv("GAX_STORE_ROOT"))
	if err != nil {
		t.Fatal(err)
	}
	sid := message.SessionID(os.Getenv("GAX_STORE_SID"))
	switch os.Getenv("GAX_STORE_MODE") {
	case "shared-guard":
		c, err := b.Guard(t.Context(), sid, false)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	case "writer-lease":
		// Only flock the lease directly so manifest state does not matter.
		l, err := b.acquireLease(sid)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
	default:
		t.Fatal("unknown helper mode")
	}
	os.Stdout.WriteString("READY\n")
	os.Stdout.Sync()
	bufio.NewReader(os.Stdin).ReadByte() // block until parent closes stdin
}

func TestCrossProcessFlocks(t *testing.T) {
	root := t.TempDir()
	sid := message.SessionID("cross-proc")
	b, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	// Session directory exists for the lease file.
	if err := os.MkdirAll(b.sessionDir(sid), 0o700); err != nil {
		t.Fatal(err)
	}

	startHelper := func(mode string) (*exec.Cmd, func()) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrossProcessHelper$")
		cmd.Env = append(os.Environ(),
			"GAX_STORE_HELPER=1", "GAX_STORE_ROOT="+root,
			"GAX_STORE_SID="+string(sid), "GAX_STORE_MODE="+mode)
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
		if err != nil || line != "READY\n" {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatalf("helper not ready: %q %v", line, err)
		}
		stop := func() {
			stdin.Close()
			cmd.Wait()
		}
		return cmd, stop
	}

	_, stopGuard := startHelper("shared-guard")
	if _, err := b.Guard(t.Context(), sid, true); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("cross-process exclusive Guard under shared = %v", err)
	}
	sh, err := b.Guard(t.Context(), sid, false)
	if err != nil {
		t.Fatalf("cross-process shared Guard alongside shared: %v", err)
	}
	sh.Close()
	stopGuard()
	ex, err := b.Guard(t.Context(), sid, true)
	if err != nil {
		t.Fatalf("exclusive Guard after helper exited: %v", err)
	}
	ex.Close()

	_, stopWriter := startHelper("writer-lease")
	if l, err := b.acquireLease(sid); err == nil {
		l.Close()
		stopWriter()
		t.Fatal("acquireLease succeeded while helper holds OS lease")
	} else if !errors.Is(err, journal.ErrLeaseBusy) {
		stopWriter()
		t.Fatalf("acquireLease err = %v, want ErrLeaseBusy", err)
	}
	stopWriter()
}
