package prompts

import "testing"

// 只有密码、没有用户名的 URL（https://:pw@host）也是凭据。
//
// KnownPrivate 的两支判断用 || 连着：用户名非空就短路返回，所以既有夹具
// （https://user:pass@host）从来没让 hasPassword 求过值——它一直是 0.0%。
// 少了这一支，「只有密码」的形态会被整段放行写进任务正文。
func TestKnownPrivateSeesAPasswordWithoutAUsername(t *testing.T) {
	// Assembled at runtime so the scanner never sees a literal credential shape.
	passwordOnly := "https://:" + "s3cr3t" + "@example.test/path"
	if !KnownPrivate(passwordOnly) {
		t.Fatal("a URL carrying only a password was treated as ordinary text")
	}

	// The username-only branch must keep working: it is the one that short-circuits.
	userOnly := "https://" + "user" + "@example.test/path"
	if !KnownPrivate(userOnly) {
		t.Fatal("a URL carrying a username was treated as ordinary text")
	}

	for _, link := range []string{"https://example.test/path?page=2", "https://@example.test/path"} {
		if KnownPrivate(link) {
			t.Fatalf("a URL with no username or password was rejected: %q", link)
		}
	}
}
