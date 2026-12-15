// Package worktreeorigin parses and redacts git remote addresses. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/worktree_origin.rs.
//
// Three concerns:
//  1. A URL may embed credentials in its userinfo. The parsed result never
//     carries them; a redacted address is what may be shown or logged.
//  2. Self-hosted and public hosting are different things — same URL shape,
//     different responsibility — so they are classified apart.
//  3. Remote address shapes differ (scp-like, ssh://, https://, local path).
//     An unrecognised form is refused, not guessed.
package worktreeorigin

import (
	"os/exec"
	"strings"
)

// Hosting is the host kind. Not being able to tell is not "public hosting".
type Hosting string

const (
	HostingGitHub     Hosting = "github"
	HostingGitLab     Hosting = "gitlab"
	HostingSelfHosted Hosting = "self_hosted"
	HostingLocal      Hosting = "local"
)

// RemoteURL is a parsed remote address. There is no username/password field —
// not omitted by accident, but because it should not exist here.
type RemoteURL struct {
	Hosting  Hosting
	Redacted string // safe to put in a log
	Host     string // empty for a local path
	Slug     string // owner/repo; for a local path the last segments, may be empty
}

// RemoteRefusal is a fixed refusal code (empty string means accepted).
type RemoteRefusal string

const (
	RefusalUnrecognized        RemoteRefusal = "remote_unrecognized"
	RefusalEmbeddedCredentials RemoteRefusal = "remote_embedded_credentials"
	RefusalGitFailed           RemoteRefusal = "remote_git_failed"
)

// hasCredentials reports whether the address embeds credentials in userinfo.
// The scheme matters: ssh://git@host/... — git is a login name, not a
// credential (SSH credentials live in keys). In http(s), any userinfo is
// treated as a credential — strict rather than lenient.
func hasCredentials(raw string) bool {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		// scp style has no scheme; user@host:path user is a login name.
		return false
	}
	scheme := raw[:idx]
	rest := raw[idx+3:]
	authorityEnd := strings.Index(rest, "/")
	if authorityEnd < 0 {
		authorityEnd = len(rest)
	}
	authority := rest[:authorityEnd]
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return false
	}
	userinfo := authority[:at]
	if userinfo == "" {
		return false
	}
	if scheme == "ssh" || scheme == "git" {
		return strings.Contains(userinfo, ":")
	}
	return true
}

func stripCredentials(raw string) string {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return raw
	}
	head := raw[:idx+3]
	rest := raw[idx+3:]
	authorityEnd := strings.Index(rest, "/")
	if authorityEnd < 0 {
		authorityEnd = len(rest)
	}
	authority := rest[:authorityEnd]
	tail := rest[authorityEnd:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		return head + authority[at+1:] + tail
	}
	return raw
}

func classify(host string, isLocal bool) Hosting {
	if isLocal {
		return HostingLocal
	}
	lower := strings.ToLower(host)
	if lower == "github.com" || strings.HasSuffix(lower, ".github.com") {
		return HostingGitHub
	}
	if lower == "gitlab.com" || strings.HasSuffix(lower, ".gitlab.com") {
		return HostingGitLab
	}
	return HostingSelfHosted
}

func trimGitSuffix(text string) string {
	return strings.TrimSuffix(text, ".git")
}

func trimSlashes(text string) string {
	return strings.Trim(text, "/")
}

// Parse parses one remote address. An address with embedded credentials can be
// recognised but is refused outright: "parsed successfully" tends to be read as
// "safe to use".
func Parse(raw string) (RemoteURL, RemoteRefusal) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return RemoteURL{}, RefusalUnrecognized
	}
	if hasCredentials(raw) {
		return RemoteURL{}, RefusalEmbeddedCredentials
	}

	// scheme://[user@]host[:port]/path
	var rest string
	matched := false
	for _, prefix := range []string{"https://", "http://", "ssh://", "git://"} {
		if strings.HasPrefix(raw, prefix) {
			rest = raw[len(prefix):]
			matched = true
			break
		}
	}
	if matched {
		authority, path := rest, ""
		if i := strings.Index(rest, "/"); i >= 0 {
			authority, path = rest[:i], rest[i+1:]
		}
		hostPort := authority
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			hostPort = authority[at+1:]
		}
		host := hostPort
		if i := strings.Index(hostPort, ":"); i >= 0 {
			host = hostPort[:i]
		}
		if host == "" && !strings.HasPrefix(raw, "file://") {
			return RemoteURL{}, RefusalUnrecognized
		}
		return RemoteURL{
			Hosting:  classify(host, host == ""),
			Redacted: stripCredentials(raw),
			Host:     host,
			Slug:     trimSlashes(trimGitSuffix(path)),
		}, ""
	}

	if path, ok := strings.CutPrefix(raw, "file://"); ok {
		return RemoteURL{Hosting: HostingLocal, Redacted: raw, Host: "", Slug: trimSlashes(path)}, ""
	}

	// scp style user@host:path
	if authority, path, ok := strings.Cut(raw, ":"); ok {
		if at := strings.Index(authority, "@"); at >= 0 {
			user := authority[:at]
			host := authority[at+1:]
			if user == "" || host == "" || path == "" {
				return RemoteURL{}, RefusalUnrecognized
			}
			return RemoteURL{
				Hosting:  classify(host, false),
				Redacted: raw,
				Host:     host,
				Slug:     trimSlashes(trimGitSuffix(path)),
			}, ""
		}
	}

	// Bare local path: absolute, ./ or ../. Do not treat any string as a path —
	// a mistyped remote name must not silently become one.
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		return RemoteURL{Hosting: HostingLocal, Redacted: raw, Host: "", Slug: trimSlashes(raw)}, ""
	}

	return RemoteURL{}, RefusalUnrecognized
}

// Read reads one configured remote's address and parses it.
//
// It uses git config --get rather than remote get-url: the latter applies
// url.<base>.insteadOf rewrites, turning a hosted address into a mirror or a
// local path and misclassifying the hosting.
func Read(repo, remote string) (RemoteURL, RemoteRefusal) {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return RemoteURL{}, RefusalUnrecognized
	}
	cmd := exec.Command("git", "config", "--get", "remote."+remote+".url")
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		return RemoteURL{}, RefusalGitFailed
	}
	return Parse(strings.TrimSpace(string(out)))
}
