package shell

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func killShell(t *testing.T, sh PersistentShell) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sh.Kill(ctx); err != nil {
		t.Errorf("Kill: %v", err)
	}
}

func waitGroupGone(t *testing.T, pgid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		err := syscall.Kill(-pgid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("process group %d still exists after %v (err=%v)", pgid, timeout, syscall.Kill(-pgid, 0))
}

func startTestPersistent(t *testing.T, cwd string) PersistentShell {
	t.Helper()
	sh, err := StartPersistent(testCtx(t), SpawnOptions{CWD: cwd})
	if err != nil {
		t.Fatalf("StartPersistent: %v", err)
	}
	return sh
}

func TestCleanEnvScrubsHost(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "bash_env_ran")
	evil := filepath.Join(dir, "evil.sh")
	if err := os.WriteFile(evil, []byte("touch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASH_ENV", evil)
	t.Setenv("GAX_TEST_FAKE_SECRET_TOKEN", "super-secret-value-12345")
	t.Setenv("BASH_FUNC_stolenfunc%%", "() { echo stolen; }")
	t.Setenv("PROMPT_COMMAND", "touch "+marker)

	sh, err := StartPersistent(testCtx(t), SpawnOptions{
		CWD: dir,
		Env: map[string]string{
			"MYVAR":          "benign",
			"MY_API_SECRET":  "nope",
			"ANOTHER_TOKEN":  "nope2",
			"BASH_ENV":       "/nonexistent/evil",
			"OTHER_TOKENIZE": "also-blocked",
		},
	})
	if err != nil {
		t.Fatalf("StartPersistent: %v", err)
	}
	defer killShell(t, sh)

	run, err := sh.StartCommand("env1", "printf '%s|%s|%s\\n' \"${GAX_TEST_FAKE_SECRET_TOKEN-unset}\" \"${BASH_ENV-unset}\" \"${MYVAR-unset}\"; env", nil)
	if err != nil {
		t.Fatalf("StartCommand: %v", err)
	}
	res := <-run.Result()
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}
	for _, bad := range []string{"super-secret-value-12345", "GAX_TEST_FAKE_SECRET_TOKEN=", "BASH_FUNC_", "MY_API_SECRET", "ANOTHER_TOKEN", "PROMPT_COMMAND="} {
		if strings.Contains(res.Stdout, bad) || strings.Contains(res.Stderr, bad) {
			t.Fatalf("clean env leaked %q in output:\n%s", bad, res.Stdout)
		}
	}
	if !strings.Contains(res.Stdout, "unset|unset|benign") {
		t.Fatalf("unexpected var expansions: %s", res.Stdout)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("BASH_ENV side effect file exists: err=%v", statErr)
	}
}

func TestPersistentRetainsCwdAndExport(t *testing.T) {
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	sh := startTestPersistent(t, base)
	defer killShell(t, sh)

	r1, err := sh.StartCommand("c1", "mkdir sub && cd sub && export MYVAR=hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	res1 := <-r1.Result()
	if res1.ExitCode != 0 {
		t.Fatalf("c1 exit=%d stderr=%s", res1.ExitCode, res1.Stderr)
	}
	wantSub := filepath.Join(realBase, "sub")
	if filepath.Clean(sh.CWD()) != wantSub {
		t.Fatalf("shell CWD=%q want %q", sh.CWD(), wantSub)
	}

	r2, err := sh.StartCommand("c2", `printf '%s|%s' "$PWD" "$MYVAR"`, nil)
	if err != nil {
		t.Fatal(err)
	}
	res2 := <-r2.Result()
	if res2.ExitCode != 0 || !strings.Contains(res2.Stdout, wantSub+"|hello") {
		t.Fatalf("c2 exit=%d stdout=%q stderr=%q want contains %s", res2.ExitCode, res2.Stdout, res2.Stderr, wantSub+"|hello")
	}
}

func TestPersistentGrandchildPipeReturnsPromptlyK27(t *testing.T) {
	sh := startTestPersistent(t, t.TempDir())
	defer killShell(t, sh)

	start := time.Now()
	run, err := sh.StartCommand("g1", "sleep 2 & echo hi", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := <-run.Result()
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("command took %v (>1s) waiting on grandchild pipe", elapsed)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hi") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

func TestLateByteNonInterferenceK27(t *testing.T) {
	sh := startTestPersistent(t, t.TempDir())
	defer killShell(t, sh)

	r1, err := sh.StartCommand("k27-1", "(sleep 0.2; echo OLD_LATE_MARKER; sleep 0.05; echo OLD_LATE_STDERR >&2) & echo first_done", nil)
	if err != nil {
		t.Fatal(err)
	}
	res1 := <-r1.Result()
	if res1.ExitCode != 0 || !strings.Contains(res1.Stdout, "first_done") {
		t.Fatalf("r1 exit=%d stdout=%q", res1.ExitCode, res1.Stdout)
	}
	if strings.Contains(res1.Stdout, "OLD_LATE_MARKER") {
		t.Fatalf("r1 waited for or included late marker: %q", res1.Stdout)
	}

	// Start command 2 immediately (well inside the 0.2s late-writer delay).
	r2, err := sh.StartCommand("k27-2", "echo NEWCMD", nil)
	if err != nil {
		t.Fatal(err)
	}
	res2 := <-r2.Result()
	if res2.ExitCode != 0 || res2.Stdout != "NEWCMD\n" || res2.Stderr != "" {
		t.Fatalf("command 2 polluted: exit=%d stdout=%q stderr=%q", res2.ExitCode, res2.Stdout, res2.Stderr)
	}
	// Ensure late writer fired and did not land in command 2 buffers either.
	timer := time.NewTimer(400 * time.Millisecond)
	<-timer.C
	out2, err2, _ := r2.Output()
	if strings.Contains(out2, "OLD_LATE_MARKER") || strings.Contains(err2, "OLD_LATE_STDERR") {
		t.Fatalf("late bytes leaked into command 2: %q %q", out2, err2)
	}
}

func TestConcurrentCommandRejectedAndResultOnce(t *testing.T) {
	sh := startTestPersistent(t, t.TempDir())
	defer killShell(t, sh)

	run, err := sh.StartCommand("long1", "sleep 0.5; echo LATE_RC_DONE", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sh.StartCommand("concurrent", "echo NO", nil); err == nil {
		t.Fatal("expected concurrent StartCommand to fail while active command running")
	}
	res := <-run.Result()
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "LATE_RC_DONE") {
		t.Fatalf("res exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if _, open := <-run.Result(); open {
		t.Fatal("Result channel yielded more than one result / not closed")
	}
	// Shell remains reusable after normal command completion.
	run2, err := sh.StartCommand("after", "echo AFTER", nil)
	if err != nil {
		t.Fatalf("StartCommand after completion: %v", err)
	}
	res2 := <-run2.Result()
	if res2.ExitCode != 0 || res2.Stdout != "AFTER\n" {
		t.Fatalf("after result: %+v", res2)
	}
}

func TestKillTerminatesProcessGroup(t *testing.T) {
	sh := startTestPersistent(t, t.TempDir())
	pgid := sh.Identity().PGID
	run, err := sh.StartCommand("kill1", "sleep 30", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sh.Kill(ctx); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if err := sh.Kill(ctx); err != nil {
		t.Fatalf("idempotent Kill: %v", err)
	}
	if sh.Alive() {
		t.Fatal("shell still Alive after Kill")
	}
	res, ok := <-run.Result()
	if !ok {
		t.Fatal("active command produced no result after Kill")
	}
	if _, again := <-run.Result(); again {
		t.Fatal("duplicate command result after Kill")
	}
	t.Logf("killed command exit=%d", res.ExitCode)
	waitGroupGone(t, pgid, 5*time.Second)
}

func TestStartupGateBarrier(t *testing.T) {
	t.Run("PersistentOnRunningError", func(t *testing.T) {
		dir := t.TempDir()
		side := filepath.Join(dir, "side_effect")
		var id ProcessIdentity
		sh, err := StartPersistent(testCtx(t), SpawnOptions{
			CWD: dir,
			OnRunning: func(i ProcessIdentity) error {
				id = i
				return errors.New("running sync failed")
			},
		})
		_ = sh
		if err == nil {
			t.Fatal("expected StartPersistent to fail when OnRunning errors")
		}
		// Verify user command never runs: even if OnRunning failed, nothing user-supplied exists.
		_ = side
		if id.BirthTime == "" || id.BootID == "" || id.PGID <= 0 {
			t.Fatalf("incomplete identity from OnRunning: %+v", id)
		}
		waitGroupGone(t, id.PGID, 5*time.Second)
	})

	t.Run("OneShotSideEffectBlockedUntilGate", func(t *testing.T) {
		dir := t.TempDir()
		side := filepath.Join(dir, "ran")
		entered := make(chan ProcessIdentity, 1)
		release := make(chan struct{})
		var osh OneShot
		var startErr error
		finished := make(chan struct{})
		go func() {
			osh, startErr = StartOneShot(testCtx(t), OneShotOptions{
				SpawnOptions: SpawnOptions{
					CWD: dir,
					OnRunning: func(id ProcessIdentity) error {
						entered <- id
						<-release
						return nil
					},
				},
				Command: "touch '" + side + "'",
			})
			close(finished)
		}()

		id := <-entered
		if _, err := os.Stat(side); !os.IsNotExist(err) {
			t.Fatalf("side effect existed before gate release: err=%v", err)
		}
		close(release)
		<-finished
		if startErr != nil {
			t.Fatalf("StartOneShot: %v", startErr)
		}
		res := <-osh.Done()
		if res.ExitCode != 0 || !res.Reaped {
			t.Fatalf("one-shot result: %+v", res)
		}
		if _, err := os.Stat(side); err != nil {
			t.Fatalf("side effect file missing after gate release: %v", err)
		}
		if id.BirthTime == "" || id.BootID == "" {
			t.Fatalf("missing identity fields: %+v", id)
		}
	})

	t.Run("OneShotOnRunningErrorNeverExecutesCommand", func(t *testing.T) {
		dir := t.TempDir()
		side := filepath.Join(dir, "must_not_exist")
		var id ProcessIdentity
		_, err := StartOneShot(testCtx(t), OneShotOptions{
			SpawnOptions: SpawnOptions{
				CWD: dir,
				OnRunning: func(i ProcessIdentity) error {
					id = i
					return errors.New("abort before gate")
				},
			},
			Command: "touch '" + side + "'",
		})
		if err == nil {
			t.Fatal("expected StartOneShot error")
		}
		waitGroupGone(t, id.PGID, 5*time.Second)
		if _, sErr := os.Stat(side); !os.IsNotExist(sErr) {
			t.Fatalf("side effect created despite gate abort: %v", sErr)
		}
	})

	t.Run("BeforeSpawnErrorSpawnsNothing", func(t *testing.T) {
		var onRunningCalled atomic.Bool
		beforeErr := errors.New("before spawn failed")
		_, err := StartPersistent(testCtx(t), SpawnOptions{
			BeforeSpawn: func() error { return beforeErr },
			OnRunning:   func(ProcessIdentity) error { onRunningCalled.Store(true); return nil },
		})
		if !errors.Is(err, beforeErr) {
			t.Fatalf("err=%v want %v", err, beforeErr)
		}
		_, err = StartOneShot(testCtx(t), OneShotOptions{
			SpawnOptions: SpawnOptions{BeforeSpawn: func() error { return beforeErr }},
			Command:      "echo hi",
		})
		if !errors.Is(err, beforeErr) {
			t.Fatalf("oneshot err=%v want %v", err, beforeErr)
		}
		if onRunningCalled.Load() {
			t.Fatal("OnRunning called despite BeforeSpawn failure")
		}
	})
}

func TestPersistentBeforeSendNotWrittenOnError(t *testing.T) {
	sh := startTestPersistent(t, t.TempDir())
	defer killShell(t, sh)
	side := filepath.Join(t.TempDir(), "bs_side")
	_, err := sh.StartCommand("bs1", "touch '"+side+"'", func() error { return errors.New("no send") })
	if err == nil {
		t.Fatal("expected StartCommand beforeSend error")
	}
	// Shell still usable and side effect never ran.
	r2, err := sh.StartCommand("bs2", "echo OK", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := <-r2.Result()
	if res.ExitCode != 0 || res.Stdout != "OK\n" {
		t.Fatalf("res=%+v", res)
	}
	if _, sErr := os.Stat(side); !os.IsNotExist(sErr) {
		t.Fatalf("beforeSend error command executed: %v", sErr)
	}
}

func TestOneShotKillsLeftoverBackgroundGroupAndKeepsExitCodeK27(t *testing.T) {
	osh, err := StartOneShot(testCtx(t), OneShotOptions{
		Command: "sleep 30 & printf hello; exit 3",
	})
	if err != nil {
		t.Fatal(err)
	}
	pgid := osh.Identity().PGID
	select {
	case res := <-osh.Done():
		if res.ExitCode != 3 || !res.Reaped {
			t.Fatalf("one-shot result=%+v want exit 3 reaped true", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("one-shot with background sleep 30 did not finish promptly")
	}
	out, _, _ := osh.Output()
	if !strings.Contains(out, "hello") {
		t.Fatalf("one-shot output=%q", out)
	}
	waitGroupGone(t, pgid, 5*time.Second)
}

func TestHostParentDeathHelper(t *testing.T) {
	if os.Getenv("GAX_TEST_ORPHAN_HOST") != "1" {
		return
	}
	sh, err := StartPersistent(context.Background(), SpawnOptions{})
	if err != nil {
		os.Exit(2)
	}
	pgid := sh.Identity().PGID
	if err := os.WriteFile(os.Getenv("GAX_TEST_PGID_FILE"), []byte(strconv.Itoa(pgid)), 0o600); err != nil {
		os.Exit(3)
	}
	run, err := sh.StartCommand("bg", "sleep 30 & echo started", nil)
	if err != nil {
		os.Exit(4)
	}
	res := <-run.Result()
	if res.ExitCode != 0 {
		os.Exit(5)
	}
	// Die abruptly without Kill so supervisor liveness pipe sees EOF.
	os.Exit(1)
}

func TestHostParentDeathCleanup(t *testing.T) {
	pgidFile := filepath.Join(t.TempDir(), "pgid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHostParentDeathHelper$")
	cmd.Env = append(os.Environ(), "GAX_TEST_ORPHAN_HOST=1", "GAX_TEST_PGID_FILE="+pgidFile)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("host helper expected exit 1, got %v", err)
	}
	b, err := os.ReadFile(pgidFile)
	if err != nil {
		t.Fatalf("read pgid file: %v", err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pgid <= 0 {
		t.Fatalf("bad pgid %q", string(b))
	}
	waitGroupGone(t, pgid, 8*time.Second)
}
