//go:build darwin

package sandbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrUnavailable 表示沙箱执行面不可用（fail-closed，不回退宿主直跑）。
var ErrUnavailable = errors.New("sandbox: sandbox-exec unavailable")

const sandboxExecPath = "/usr/bin/sandbox-exec"

// Available 探测 sandbox-exec 是否存在。
func Available() bool {
	_, err := os.Stat(sandboxExecPath)
	return err == nil
}

// DenyEntry 是一条被沙箱拒绝的操作。
type DenyEntry struct {
	Process string
	PID     int
	Op      string
	Path    string
}

// Result 是沙箱内执行结果。
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
	TimedOut bool
	// Denied 是归因到本命令进程组的 deny 条目（op+path 去重，上限 16）。
	Denied []DenyEntry
}

// Opts 是一次沙箱执行。
type Opts struct {
	Workspace string
	Command   string
	Network   bool // false=TierSandboxSafe, true=TierNetworkRequired
	// Env 附加环境变量（在净化后的基础环境上追加）。
	Env []string
	// Timeout 单次执行上限；0 = 120s。
	Timeout time.Duration
	// CaptureDeny 关闭 deny 归因（测试加速用）。
	CaptureDeny bool
}

// denyLineRe 对齐 axiom：`bash(71136) deny(1) file-read-metadata /Users/x/.ssh`
var denyLineRe = regexp.MustCompile(`([A-Za-z0-9_.@/-]+)\((\d+)\)\s+deny\(\d+\)\s+(\S+)\s+(.+)$`)

// Run 在 seatbelt 沙箱内执行命令。
func Run(ctx context.Context, opts Opts) (Result, error) {
	if !Available() {
		return Result{}, ErrUnavailable
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Result{}, err
	}
	tmpDir := os.TempDir()
	ws, err := ValidateProfilePath(opts.Workspace, "workspace")
	if err != nil {
		return Result{}, err
	}
	tmpReal, err := ValidateProfilePath(tmpDir, "tmpdir")
	if err != nil {
		return Result{}, err
	}
	tier := TierSandboxSafe
	if opts.Network {
		tier = TierNetworkRequired
	}
	profile, err := GenerateProfile(ProfileParams{Workspace: ws, Home: home, TmpDir: tmpReal, Tier: tier})
	if err != nil {
		return Result{}, err
	}
	profileFile, err := os.CreateTemp(tmpReal, "gax-sbx-*.sb")
	if err != nil {
		return Result{}, err
	}
	profilePath := profileFile.Name()
	if _, err := profileFile.WriteString(profile); err != nil {
		profileFile.Close()
		return Result{}, err
	}
	if err := profileFile.Close(); err != nil {
		return Result{}, err
	}
	defer os.Remove(profilePath)

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}

	var logCmd *exec.Cmd
	var logBuf *strings.Builder
	var logDone chan struct{}
	if opts.CaptureDeny {
		logCmd = exec.Command("/usr/bin/log", "stream", "--style", "syslog",
			"--predicate", `sender == "Sandbox" AND eventMessage CONTAINS[c] "deny"`)
		stdout, perr := logCmd.StdoutPipe()
		if perr == nil {
			logCmd.Stderr = io.Discard
			logBuf = &strings.Builder{}
			logDone = make(chan struct{})
			done := logDone
			buf := logBuf
			go func() {
				data, _ := io.ReadAll(stdout)
				buf.Write(data)
				close(done)
			}()
			if serr := logCmd.Start(); serr != nil {
				logBuf = nil
				logDone = nil
			}
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, sandboxExecPath,
		"-f", profilePath,
		"-D", "WORKSPACE="+ws,
		"-D", "HOME="+home,
		"-D", "TMPDIR="+tmpReal,
		"/bin/bash", "-c", opts.Command)
	// 净化环境：API key 不进入子进程。
	cmd.Env = []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin",
		"HOME=" + home,
		"TMPDIR=" + tmpReal,
		"GAX_SANDBOX=1",
		"GIT_CONFIG_NOSYSTEM=1",
		"LANG=" + localeOrDefault(),
	}
	cmd.Env = append(cmd.Env, opts.Env...)
	// cwd 必须在沙箱可读范围内：固定为工作区根（与 axiom bash 语义一致）。
	cmd.Dir = ws
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Start()
	if runErr != nil {
		if logCmd != nil && logCmd.Process != nil {
			_ = logCmd.Process.Kill()
			_ = logCmd.Wait()
		}
		return Result{}, fmt.Errorf("sandbox: start: %w", runErr)
	}
	waitErr := cmd.Wait()

	res := Result{Stdout: outBuf.String(), Stderr: errBuf.String()}
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	if runCtx.Err() == context.DeadlineExceeded && res.ExitCode != 0 {
		res.TimedOut = true
	}

	// deny 归因：读协程边流边累积；等日志投递宽限（实测 ~20ms，给 800ms）
	// 后杀掉 log stream，等读协程收尾（上限 2s），再解析累积文本。
	if logCmd != nil {
		time.Sleep(800 * time.Millisecond)
		pgid := cmd.Process.Pid
		if logCmd.Process != nil {
			_ = logCmd.Process.Kill()
			_ = logCmd.Wait()
		}
		if logDone != nil {
			select {
			case <-logDone:
			case <-time.After(2 * time.Second):
			}
		}
		res.Denied = parseDenies(logBuf.String(), pgid)
	}
	return res, nil
}

func localeOrDefault() string {
	if l := os.Getenv("LANG"); l != "" {
		return l
	}
	return "en_US.UTF-8"
}

// parseDenies 从日志行提取归因到 pgid 的 deny 条目（op+path 去重，上限 16）。
func parseDenies(log string, pgid int) []DenyEntry {
	seen := map[string]bool{}
	var out []DenyEntry
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		m := denyLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		// 归属：deny 行到达时进程刚被拒仍存活；pid 反查 pgid 归属本命令组。
		if !inGroup(pid, pgid) {
			continue
		}
		key := m[3] + "\x00" + m[4]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, DenyEntry{Process: m[1], PID: pid, Op: m[3], Path: m[4]})
		if len(out) >= 16 {
			break
		}
	}
	return out
}

// inGroup 判断 pid 是否属于 pgid 所在进程组（被拒进程可能已退出：归本命令）。
func inGroup(pid, pgid int) bool {
	if pid == pgid {
		return true
	}
	g, err := syscall.Getpgid(pid)
	if err != nil {
		// 进程已退出：日志窗口内的死进程按本命令归属（外部噪声概率可忽略）。
		return true
	}
	return g == pgid
}
