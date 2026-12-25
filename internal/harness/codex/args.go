package codex

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// sessionKeys are the config keys the session sets itself.
var sessionKeys = []string{"developer_instructions", "shell_environment_policy", "skills"}

// readArgs reads the user's Codex arguments: the session's folder (cwd unless
// given), the selected profile, and the arguments without the folder. Nothing
// from a bare -- on is read. No error repeats a -c value.
func readArgs(args []string, cwd string) (dir, profile string, rest []string, err error) {
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	// First, so that neither is missed as the value of another option.
	for _, a := range args[:end] {
		switch {
		case a == "resume" || a == "fork":
			return "", "", nil, fmt.Errorf("codex: %s is refused: a session cannot continue an earlier conversation, "+
				"because it could belong to another role or worktree. rig holds the state of the work, "+
				"so start a new session and it picks the work up from there", a)
		case a == "--worktree" || strings.HasPrefix(a, "--worktree="):
			return "", "", nil, errors.New("codex: --worktree is refused: Codex would start in a new worktree, " +
				"which is not the folder the packs were worked out for and has no skill copies")
		}
	}
	dir = cwd
	given := false
	for i := 0; i < end; i++ {
		a := args[i]
		// value is what follows an option that stands alone.
		value := ""
		if i+1 < len(args) {
			value = args[i+1]
		}
		if folder, ok := attached(a, "-C", "--cd"); ok || a == "-C" || a == "--cd" {
			// Removing the folder would hand that option the argument after it.
			if i > 0 && slices.Contains([]string{"-c", "--config", "-p", "--profile"}, args[i-1]) {
				return "", "", nil, fmt.Errorf("codex: %s has no value: a folder option follows it", args[i-1])
			}
			if !ok {
				if isOption(value) {
					value = ""
				}
				folder = value
				i++
			}
			if folder == "" {
				return "", "", nil, errors.New("codex: -C or --cd needs a folder")
			}
			if given {
				return "", "", nil, errors.New("codex: the folder is given twice; give -C or --cd once")
			}
			dir, given = folder, true
			continue
		}
		rest = append(rest, a)
		if name, ok := attached(a, "-p", "--profile"); ok {
			profile = name
		} else if (a == "-p" || a == "--profile") && !isOption(value) {
			profile = value
		}
		override, ok := attached(a, "-c", "--config")
		if !ok && (a == "-c" || a == "--config") {
			override = value
		}
		if key := sessionKey(override); key != "" {
			// Only the key: what follows it can hold a secret.
			return "", "", nil, fmt.Errorf("codex: -c %s is refused: the session sets %s", key, key)
		}
	}
	return dir, profile, append(rest, args[end:]...), nil
}

// attached is the value written in the same argument as its option: -xV, -x=V
// or --long=V.
func attached(a, short, long string) (string, bool) {
	if v, ok := strings.CutPrefix(a, long+"="); ok {
		return v, true
	}
	if v, ok := strings.CutPrefix(a, short); ok && v != "" {
		return strings.TrimPrefix(v, "="), true
	}
	return "", false
}

// isOption reports whether an argument cannot be an option's separate value.
func isOption(a string) bool { return len(a) > 1 && a[0] == '-' }

// sessionKey is the session's key that a key=value override sets, or "". Codex
// takes the key as what comes before the first =, trimmed.
func sessionKey(override string) string {
	key, _, _ := strings.Cut(override, "=")
	key, _, _ = strings.Cut(strings.TrimSpace(key), ".")
	if slices.Contains(sessionKeys, key) {
		return key
	}
	return ""
}
