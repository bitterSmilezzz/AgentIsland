package installed

import (
	"os"
	"path/filepath"
	"testing"
)

// ScanBundles 的第二个返回值决定界面能不能说「没装」：只要有一个 .app 的
// Info.plist 读不出来（读失败、二进制 plist、没有 CFBundleIdentifier），
// 负数证据就不成立，只能回答「不知道」。
//
// 三个形状必须各自单独成一个目录。放在同一个目录里就测不出差别：去掉其中
// 一支的计数，另外两支仍然把 unreadable 抬起来，canProve 依旧是 false，
// 整个用例照样通过——那是一条什么都没钉住的断言。
func TestScanBundlesStaysSilentAboutThingsItCouldNotRead(t *testing.T) {
	cases := []struct {
		name  string
		build func(dir string)
	}{
		{
			// A .app whose Contents has no Info.plist at all: reading fails.
			name: "missing plist",
			build: func(dir string) {
				if err := os.MkdirAll(filepath.Join(dir, "Broken.app", "Contents"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "binary plist",
			build: func(dir string) {
				writePlist(t, filepath.Join(dir, "Binary.app", "Contents"), "bplist00")
			},
		},
		{
			// Readable XML, but nothing names the bundle.
			name: "no identifier",
			build: func(dir string) {
				writePlist(t, filepath.Join(dir, "Odd.app", "Contents"),
					"<?xml version=\"1.0\"?><plist><dict></dict></plist>")
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.build(dir)
			ids, canProve := ScanBundles([]string{dir})
			if canProve {
				t.Fatalf("%s must remove negative evidence; the UI would claim a tool is missing when it was never read", c.name)
			}
			if len(ids) != 0 {
				t.Fatalf("%s named a bundle anyway: %v", c.name, ids)
			}
		})
	}

	// A readable identifier proves the scan worked and names the bundle.
	dir := t.TempDir()
	writePlist(t, filepath.Join(dir, "Good.app", "Contents"),
		"<?xml version=\"1.0\"?><plist><dict><key>CFBundleIdentifier</key><string>com.example.good</string></dict></plist>")
	ids, canProve := ScanBundles([]string{dir})
	if !canProve {
		t.Fatal("a directory where every plist was read must keep negative evidence")
	}
	if !ids["com.example.good"] {
		t.Fatalf("a readable identifier was not picked up: %v", ids)
	}

	// Identity is compared case-insensitively elsewhere (IsInstalled lowercases
	// the key it looks up), so the scan must store the identifier folded too.
	// A mixed-case identifier kept verbatim would never match that lookup.
	mixed := t.TempDir()
	writePlist(t, filepath.Join(mixed, "Mixed.app", "Contents"),
		"<?xml version=\"1.0\"?><plist><dict><key>CFBundleIdentifier</key><string>com.Example.MixedCase</string></dict></plist>")
	folded, _ := ScanBundles([]string{mixed})
	if !folded["com.example.mixedcase"] {
		t.Fatalf("a mixed-case identifier must be stored folded, IsInstalled looks it up that way: %v", folded)
	}
	if folded["com.Example.MixedCase"] {
		t.Fatal("the identifier was stored verbatim; a mixed-case one would never match IsInstalled")
	}
}

func writePlist(t *testing.T, contents, body string) {
	t.Helper()
	if err := os.MkdirAll(contents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
