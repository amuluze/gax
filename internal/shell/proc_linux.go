//go:build linux

package shell

import (
	"os"
	"strconv"
	"strings"
	"time"
)

func bootID() string {
	if b, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	return strconv.FormatInt(time.Now().Unix(), 10)
}

func processBirthTime(pid int) string {
	// Field 22 (starttime) in /proc/<pid>/stat; comm in parens may contain spaces.
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		s := string(b)
		if idx := strings.LastIndexByte(s, ')'); idx >= 0 && idx+2 < len(s) {
			fields := strings.Fields(s[idx+2:])
			// fields[0] is field 3 (state), so field 22 is index 19.
			if len(fields) > 19 {
				return fields[19]
			}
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
