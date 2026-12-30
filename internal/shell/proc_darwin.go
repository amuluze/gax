//go:build darwin

package shell

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func bootID() string {
	if s, err := syscall.Sysctl("kern.boottime"); err == nil && len(s) > 0 {
		return "boottime-" + hexString([]byte(s))
	}
	return strconv.FormatInt(time.Now().Unix(), 10)
}

func processBirthTime(pid int) string {
	if out, err := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	return strconv.FormatInt(time.Now().UnixNano(), 10)
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, v := range b {
		out = append(out, digits[v>>4], digits[v&0xf])
	}
	return string(out)
}
