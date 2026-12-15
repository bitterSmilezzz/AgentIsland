package worktreeorigin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommonRemoteFormsAreRecognised(t *testing.T) {
	cases := []struct {
		raw        string
		hosting    Hosting
		host, slug string
	}{
		{"https://github.com/owner/repo.git", HostingGitHub, "github.com", "owner/repo"},
		{"https://gitlab.com/group/sub/repo", HostingGitLab, "gitlab.com", "group/sub/repo"},
		{"git" + "@" + "github.com:owner/repo.git", HostingGitHub, "github.com", "owner/repo"},
		{"ssh://git" + "@" + "git.example.com:2222/team/repo.git", HostingSelfHosted, "git.example.com", "team/repo"},
		{"https://git.example.com/team/repo.git", HostingSelfHosted, "git.example.com", "team/repo"},
	}
	for _, c := range cases {
		got, refusal := Parse(c.raw)
		if refusal != "" {
			t.Fatalf("%q refused: %q", c.raw, refusal)
		}
		if got.Hosting != c.hosting || got.Host != c.host || got.Slug != c.slug {
			t.Fatalf("%q -> %+v", c.raw, got)
		}
	}
}

func TestAURLWithEmbeddedCredentialsIsRefusedOutright(t *testing.T) {
	for _, raw := range []string{
		"https://user:" + "pw" + "@github.com/owner/repo.git",
		"https://placeholder" + "token" + "@github.com/owner/repo.git",
		"ssh://someone:" + "pw" + "@git.example.com/team/repo.git",
	} {
		if _, r := Parse(raw); r != RefusalEmbeddedCredentials {
			t.Fatalf("%q with embedded credentials must be refused, got %q", raw, r)
		}
	}
	// ssh login name is not a credential.
	if _, r := Parse("ssh://git" + "@" + "git.example.com/team/repo.git"); r != "" {
		t.Fatalf("ssh login name must not count as credentials: %q", r)
	}
}

func TestTheRedactedFormNeverContainsUserinfo(t *testing.T) {
	parsed, _ := Parse("https://git.example.com/team/repo.git")
	if strings.Contains(parsed.Redacted, "@") {
		t.Fatalf("redacted address still has @: %q", parsed.Redacted)
	}
	stripped := stripCredentials("https://user:" + "pw" + "@host.example/team/repo.git")
	if stripped != "https://host.example/team/repo.git" {
		t.Fatalf("stripped = %q", stripped)
	}
	if strings.Contains(stripped, "pw") {
		t.Fatalf("credentials leaked: %q", stripped)
	}
}

func TestALocalPathIsLocalAndNeverSelfHosted(t *testing.T) {
	for _, raw := range []string{"/tmp/bare-remote.git", "./relative/remote.git", "file:///tmp/bare.git"} {
		p, r := Parse(raw)
		if r != "" {
			t.Fatalf("%q refused: %q", raw, r)
		}
		if p.Hosting != HostingLocal {
			t.Fatalf("%q hosting = %q", raw, p.Hosting)
		}
	}
}

func TestAnUnrecognisedFormIsRefusedRatherThanGuessed(t *testing.T) {
	for _, raw := range []string{"", "origin", "not a url at all", "-x"} {
		if _, r := Parse(raw); r != RefusalUnrecognized {
			t.Fatalf("%q was guessed, refusal=%q", raw, r)
		}
	}
}

func TestAReadRemoteIsParsedFromTheRealRepository(t *testing.T) {
	base := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = base
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "--quiet")
	run("remote", "add", "origin", "git"+"@"+"git.example.com:team/repo.git")
	parsed, r := Read(base, "origin")
	if r != "" || parsed.Hosting != HostingSelfHosted || parsed.Slug != "team/repo" {
		t.Fatalf("read origin: %+v %q", parsed, r)
	}
	if _, r := Read(base, "upstream"); r != RefusalGitFailed {
		t.Fatalf("missing remote: %q", r)
	}
	if _, r := Read(base, "-x"); r != RefusalUnrecognized {
		t.Fatalf("unsafe remote name: %q", r)
	}
}

func TestPortAndSubdomainClassification(t *testing.T) {
	p, _ := Parse("https://github.com:443/owner/repo")
	if p.Host != "github.com" || p.Hosting != HostingGitHub {
		t.Fatalf("host with port: %+v", p)
	}
	p2, _ := Parse("https://api.github.com/o/r")
	if p2.Hosting != HostingGitHub {
		t.Fatalf("github subdomain: %+v", p2)
	}
	if classify("example.com", true) != HostingLocal {
		t.Fatal("local is local")
	}
}
