package installed

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// 采样器每拍都会调 RefreshIfNeeded（go-desktop/cmd/agentisland/sampler_darwin.go:424），
// 但缓存重扫这一段此前零覆盖。重扫有三件事会静默坏掉。
//
// 一是合并而不是替换：装着时不报坏，卸载之后旧的正值会一直留着。
// 二是漏掉 Warmed：此后 IsInstalled 对一切工具都返回 nil（未知），
// 界面上「已安装/未安装」那一列整体退化成「不知道」，而其余用例仍然全绿。
// 三是漏掉 LastRefresh：每拍都重扫一遍 /Applications，缓存等于没有。
func TestRefreshReplacesInsteadOfMergingAndStaysWarm(t *testing.T) {
	const probe = "agentisland-refresh-probe"
	dir := t.TempDir()
	t.Setenv("PATH", dir)

	// A stale positive: the cache says the tool is installed, the filesystem says otherwise.
	cache := &Apps{
		CLIs:            map[string]bool{probe: true},
		Bundles:         map[string]bool{},
		CanProveAbsence: true,
		Warmed:          true,
		LastRefresh:     time.Now().Add(-time.Hour),
	}
	before := cache.LastRefresh
	cache.Refresh([]string{probe})

	if !cache.Warmed {
		t.Fatal("a rescan left the cache cold; IsInstalled would answer nil for every tool from now on")
	}
	if !cache.LastRefresh.After(before) {
		t.Fatal("a rescan did not advance LastRefresh; every sample would scan again")
	}
	if cache.CLIs[probe] {
		t.Fatal("the rescan merged the old entry instead of replacing it: an uninstalled tool still reads as installed")
	}
	if cache.Bundles == nil {
		t.Fatal("the rescan dropped the bundle map")
	}

	// A cold cache must be warmed by the rescan. Without this, the stale-positive
	// assertions above would all be satisfied by a cache that was already warm.
	cold := &Apps{LastRefresh: time.Now().Add(-time.Hour)}
	cold.Refresh([]string{probe})
	if !cold.Warmed {
		t.Fatal("a rescan of a cold cache left it cold; every later IsInstalled answers nil")
	}

	// The refresh must actually look at the filesystem, not just reset the clock.
	// The spelling is platform-specific: Windows resolves a bare name to
	// `name.exe`, so writing the bare one there would test nothing.
	spelling := probe
	if runtime.GOOS == "windows" {
		spelling = probe + ".exe"
	}
	script := filepath.Join(dir, spelling)
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cache.Refresh([]string{probe})
	if !cache.CLIs[probe] {
		t.Fatal("a program on PATH was not picked up by the rescan")
	}
}

// RefreshIfNeeded 的返回值被调用方丢弃，但它的三条分支各有后果：
// 新鲜时不该重扫（否则每拍扫一遍 /Applications），过期时必须重扫，
// 而 nil 接收者必须原样返回「该刷新」而不是崩掉采样线程。
func TestRefreshIfNeededAnswersWithoutRescanningAYoungCache(t *testing.T) {
	cache := New(nil)
	cache.LastRefresh = time.Now()
	stamp := cache.LastRefresh
	if refreshed := cache.RefreshIfNeeded(nil, time.Minute); refreshed {
		t.Fatal("a young cache was rescanned on every sample")
	}
	if !cache.LastRefresh.Equal(stamp) {
		t.Fatal("the young-cache branch touched the cache anyway")
	}

	cache.LastRefresh = time.Now().Add(-time.Hour)
	if refreshed := cache.RefreshIfNeeded(nil, time.Minute); !refreshed {
		t.Fatal("an expired cache was left stale")
	}
	if !cache.Warmed {
		t.Fatal("an expired cache was not warmed")
	}

	var nilCache *Apps
	if refreshed := nilCache.RefreshIfNeeded(nil, time.Minute); !refreshed {
		t.Fatal("a missing cache must answer 'refresh', not 'cache is fine'")
	}
}

// A LastRefresh stamped by a clock that was later moved backwards is in the
// future, so time.Since is negative. "Negative is less than maxAge" would keep
// the cache and call it young -- exactly the shape this repo keeps failing on:
// an unknown age reported as a fresh one. The honest answer is to rescan: the
// age cannot be trusted, and a stale install list is what the user sees as
// "this app is not installed" right after installing it.
func TestRefreshIfNeededRescansWhenTheStampIsInTheFuture(t *testing.T) {
	cache := New(nil)
	cache.LastRefresh = time.Now().Add(time.Hour)
	if refreshed := cache.RefreshIfNeeded(nil, time.Minute); !refreshed {
		t.Fatal("a stamp dated ahead of the clock must not be treated as a young cache")
	}
	if !cache.Warmed {
		t.Fatal("the rescan did not warm the cache")
	}
	if cache.LastRefresh.After(time.Now().Add(time.Second)) {
		t.Fatal("the rescan must restamp LastRefresh with the current clock")
	}
}
