package cleaner

import (
	"strings"

	"agentisland.local/core/agents"
)

func normalizeEntry(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	return strings.ToLower(strings.ReplaceAll(value, "\\", "/")), true
}

func commandEntry(name, exe string, argv []string) (string, bool) {
	runtime := name
	if index := strings.LastIndexAny(exe, "/\\"); index >= 0 && index+1 < len(exe) {
		runtime = exe[index+1:]
	}
	runtime = strings.ToLower(runtime)
	runtime = strings.TrimSuffix(runtime, ".exe")
	python := strings.HasPrefix(runtime, "python")
	if python {
		for _, suffix := range strings.Split(strings.TrimPrefix(runtime, "python"), "") {
			_ = suffix
		}
		rest := strings.TrimPrefix(runtime, "python")
		valid := true
		for _, character := range rest {
			if !(character >= '0' && character <= '9') && character != '.' {
				valid = false
			}
		}
		python = valid
	}
	node := runtime == "node" || runtime == "nodejs" || runtime == "bun"
	if !python && !node {
		if exe == "" {
			if len(argv) > 0 {
				return normalizeEntry(argv[0])
			}
			return normalizeEntry(name)
		}
		return normalizeEntry(exe)
	}
	if node && len(argv) > 0 {
		alias := argv[0]
		base := alias
		if index := strings.LastIndexAny(alias, "/\\"); index >= 0 {
			base = alias[index+1:]
		}
		base = strings.TrimSuffix(strings.ToLower(base), ".exe")
		if base != "" && base != "node" && base != "nodejs" && base != "bun" && !strings.HasPrefix(alias, "-") && !strings.ContainsAny(base, " \t") && !strings.Contains(base, "=") {
			return normalizeEntry(alias)
		}
	}
	args := argv
	if len(args) > 0 {
		args = args[1:]
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "-" {
			return "", false
		}
		if arg == "--" {
			if index+1 < len(args) {
				return normalizeEntry(args[index+1])
			}
			return "", false
		}
		if python {
			if arg == "-c" || strings.HasPrefix(arg, "-c") {
				return "", false
			}
			if arg == "-m" {
				if index+1 < len(args) {
					return normalizeEntry(args[index+1])
				}
				return "", false
			}
			if module := strings.TrimPrefix(arg, "-m"); module != arg && module != "" {
				return normalizeEntry(module)
			}
			if arg == "-W" || arg == "-X" || arg == "--check-hash-based-pycs" {
				index++
				continue
			}
			if strings.HasPrefix(arg, "-W") || strings.HasPrefix(arg, "-X") {
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) <= 3 {
				continue
			}
		} else {
			if strings.HasPrefix(arg, "-e") || strings.HasPrefix(arg, "-p") || arg == "--eval" || arg == "--print" {
				continue
			}
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return normalizeEntry(arg)
	}
	return "", false
}

func entryMatchesHint(entry, hint string) bool {
	hint = strings.ToLower(strings.ReplaceAll(hint, "\\", "/"))
	if hint == "" {
		return false
	}
	stem := entry
	for _, extension := range []string{".js", ".cjs", ".mjs", ".ts", ".cts", ".mts", ".py", ".exe"} {
		if strings.HasSuffix(entry, extension) {
			stem = strings.TrimSuffix(entry, extension)
			break
		}
	}
	for _, candidate := range []string{entry, stem} {
		if strings.Contains(hint, "/") {
			if strings.HasSuffix(candidate, hint) {
				prefix := strings.TrimSuffix(candidate, hint)
				if prefix == "" || strings.HasSuffix(prefix, "/") {
					return true
				}
			}
		} else {
			base := candidate
			if index := strings.LastIndex(candidate, "/"); index >= 0 {
				base = candidate[index+1:]
			}
			if base == hint {
				return true
			}
		}
	}
	return false
}

// ProfileMatchesArgv mirrors Rust procmon::profile_matches including argv hints.
func ProfileMatchesArgv(profile agents.AgentProfile, name, exe string, argv []string) bool {
	entry, hasEntry := commandEntry(name, exe, argv)
	if len(profile.ProcessNames) == 0 && len(profile.CmdlineHints) == 0 {
		return false
	}
	lower := strings.ToLower(name)
	lower = strings.TrimSuffix(lower, ".exe")
	nameHit := false
	for _, want := range profile.ProcessNames {
		want = strings.ToLower(want)
		if lower == want || strings.HasPrefix(lower, want+" ") {
			nameHit = true
		}
	}
	hintHit := false
	if hasEntry {
		for _, hint := range profile.CmdlineHints {
			if entryMatchesHint(entry, hint) {
				hintHit = true
			}
		}
	}
	if !nameHit && !hintHit {
		return false
	}
	lowerExe := strings.ToLower(exe)
	if len(profile.PathContains) > 0 {
		matched := false
		for _, anchor := range profile.PathContains {
			if strings.Contains(lowerExe, strings.ToLower(anchor)) {
				matched = true
			}
		}
		if !matched {
			return false
		}
	}
	for _, exclude := range profile.PathExcludes {
		if strings.Contains(lowerExe, strings.ToLower(exclude)) {
			return false
		}
	}
	return true
}
