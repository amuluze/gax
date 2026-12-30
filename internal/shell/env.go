package shell

import (
	"os"
	"sort"
	"strings"
)

// Fixed minimal PATH for all Agent shells; host PATH is never inherited.
const safePath = "/usr/bin:/bin:/usr/sbin:/sbin"

// sensitiveSubstrings are rejected (case-insensitively) in override variable names
// so secrets, loader hooks, shell startup hooks and exported functions never leak.
var sensitiveSubstrings = []string{
	"SECRET",
	"TOKEN",
	"PASSWORD",
	"PASSWD",
	"CREDENTIAL",
	"KEY",
	"ENV", // BASH_ENV, ENV, *ENV*
	"BASH_FUNC_",
	"SHELLOPTS",
	"BASHOPTS",
	"PROMPT_COMMAND",
	"LD_",
	"DYLD_",
	"PROXY",
	"GAX_SHELL_SUPERVISOR",
}

func deniedEnvKey(key string) bool {
	if key == "" || strings.ContainsAny(key, "=\x00") {
		return true
	}
	up := strings.ToUpper(key)
	if strings.HasPrefix(up, "PS1") || strings.HasPrefix(up, "PS2") || strings.HasPrefix(up, "PS4") {
		return true
	}
	for _, sub := range sensitiveSubstrings {
		if strings.Contains(up, sub) {
			return true
		}
	}
	return false
}

// CleanEnv builds a minimal allowlisted environment and merges non-sensitive overrides.
func CleanEnv(overrides map[string]string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/tmp"
	}
	tmp := os.TempDir()
	if tmp == "" {
		tmp = "/tmp"
	}
	base := map[string]string{
		"PATH":   safePath,
		"HOME":   home,
		"TMPDIR": tmp,
		"LANG":   "C.UTF-8",
		"LC_ALL": "C.UTF-8",
		"TERM":   "dumb",
	}
	for k, v := range overrides {
		if deniedEnvKey(k) || strings.ContainsRune(v, '\x00') {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			// Keep controlled PATH only.
			continue
		}
		base[k] = v
	}
	keys := make([]string, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+base[k])
	}
	return out
}
