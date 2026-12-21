package rails

import (
	"errors"
	"github.com/amu/gax/internal/term"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func osWriteFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

// localhostSSHd 探测本机 22 端口是否有 sshd。
func localhostSSHd() bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:22", time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// ---- 注册表 ----

func TestHostRegistryRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh-hosts.json")
	r, err := NewHostRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	// 空注册表。
	if hosts, err := r.List(); err != nil || len(hosts) != 0 {
		t.Fatalf("empty: %v %v", hosts, err)
	}
	if err := r.Add(SSHHost{Name: "prod", Host: "10.0.0.1", User: "deploy", Port: 2222}); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(SSHHost{Name: "alpha", Host: "a.example.com"}); err != nil {
		t.Fatal(err)
	}
	hosts, err := r.List()
	if err != nil || len(hosts) != 2 {
		t.Fatalf("list: %v %v", hosts, err)
	}
	// 名字序：alpha < prod。
	if hosts[0].Name != "alpha" || hosts[1].Name != "prod" {
		t.Fatalf("order: %v", hosts)
	}
	if hosts[1].Target() != "deploy@10.0.0.1:2222" {
		t.Fatalf("target: %s", hosts[1].Target())
	}
	// 重名拒绝。
	if err := r.Add(SSHHost{Name: "prod", Host: "x"}); err == nil {
		t.Fatal("duplicate must fail")
	}
	// 删除。
	if err := r.Remove("alpha"); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("alpha"); err == nil {
		t.Fatal("remove missing must fail")
	}
	hosts, _ = r.List()
	if len(hosts) != 1 || hosts[0].Name != "prod" {
		t.Fatalf("after remove: %v", hosts)
	}
}

// 损坏注册表 fail-closed：拒读不回退空集。
func TestHostRegistryCorruptRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh-hosts.json")
	if err := writeFile(path, "{broken json"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHostRegistry(path); !errors.Is(err, ErrRegistryCorrupt) {
		t.Fatalf("err = %v", err)
	}
	// 结构合法但记录非法（空 host）→ 同样拒绝。
	if err := writeFile(path, `[{"name":"x","host":""}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHostRegistry(path); !errors.Is(err, ErrRegistryCorrupt) {
		t.Fatalf("bad entry err = %v", err)
	}
	// 重名拒绝。
	if err := writeFile(path, `[{"name":"x","host":"a"},{"name":"x","host":"b"}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHostRegistry(path); !errors.Is(err, ErrRegistryCorrupt) {
		t.Fatalf("dup err = %v", err)
	}
}

func writeFile(path, content string) error {
	return osWriteFile(path, content)
}

// ---- SSH 命令构造 ----

func TestSSHCommandArgs(t *testing.T) {
	h := SSHHost{Name: "prod", Host: "10.0.0.1", User: "deploy", Port: 2222}
	cmd := SSHCommand(h, "/tmp/gax")
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"-tt",
		"ControlMaster=auto",
		"ControlPath=/tmp/gax/cm-deploy@10.0.0.1:2222",
		"ControlPersist=600",
		"-p", "2222",
		"deploy@10.0.0.1",
	} {
		if !contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	// 无 dataDir → 不启用 ControlMaster。
	cmd2 := SSHCommand(h, "")
	joined2 := strings.Join(cmd2.Args, " ")
	if contains(joined2, "ControlMaster") {
		t.Fatalf("no master expected: %s", joined2)
	}
	// 默认端口不带 -p。
	cmd3 := SSHCommand(SSHHost{Name: "a", Host: "h"}, "")
	if contains(strings.Join(cmd3.Args, " "), "-p") {
		t.Fatal("default port must omit -p")
	}
	// % 转义。
	sock := controlSocket("/d", SSHHost{Name: "x", Host: "a%b"})
	if !contains(sock, "a%%b") {
		t.Fatalf("percent escape: %s", sock)
	}
}

// ---- live：localhost sshd（条件跳过：无 sshd 或无密钥认证则跳过）----

func TestSSHLiveLocalhost(t *testing.T) {
	if !localhostSSHd() {
		t.Skip("localhost:22 无 sshd（系统设置→共享→远程登录未开），跳过 live")
	}
	h := SSHHost{Name: "local", Host: "127.0.0.1", User: currentUser(), Port: 22}
	// 测试用隔离 known_hosts（accept-new）：生产 rail 保持系统 known_hosts，
	// 主机键确认由用户在 PTY 内逐次完成。
	kh := filepath.Join("/tmp", "gax-kh-live")
	extra := []string{"-o", "UserKnownHostsFile=" + kh, "-o", "StrictHostKeyChecking=accept-new"}
	// ControlPath 是 unix 套接字（104 字节上限）：测试 dataDir 用短路径。
	cmDir := "/tmp/gax-cm-live"
	os.RemoveAll(cmDir)
	s, err := StartSSHWithArgs(h, cmDir, 80, 24, extra)
	if err != nil {
		t.Skipf("ssh 启动失败（无密钥认证）: %v", err)
	}
	defer os.RemoveAll(cmDir)
	defer s.Close()
	_, _ = s.Write([]byte("echo ssh-live-$((6*7))\r"))
	found := false
	waitFor(t, 6*time.Second, func() bool {
		s.View(func(tm *term.Terminal) {
			_, rows := tm.Size()
			for row := 0; row < rows; row++ {
				if contains(tm.RowText(row), "ssh-live-42") {
					found = true
				}
			}
		})
		return found
	})
	if !found {
		t.Fatal("remote echo not observed")
	}
	s.Close()
	select {
	case <-s.Dead():
	case <-time.After(3 * time.Second):
		t.Fatal("ssh session must die after close")
	}
}

// TestSSHExtraArgsPassthrough ProxyJump 等高级选项原样透传（追加在 target 前）。
func TestSSHExtraArgsPassthrough(t *testing.T) {
	h := SSHHost{Name: "jumped", User: "deploy", Host: "10.0.0.1", ExtraArgs: []string{"-J", "bastion:22"}}
	cmd := SSHCommand(h, "")
	joined := strings.Join(cmd.Args[1:], " ")
	if !strings.Contains(joined, "-J bastion:22 deploy@10.0.0.1") {
		t.Fatalf("extraArgs 位置错误: %s", joined)
	}
}
