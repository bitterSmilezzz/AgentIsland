//go:build darwin && cgo

package projectauth

import (
	"testing"
)

// 同一项目第二次确认时才走 sameRoles：它决定这次确认算不算「授权变更」。
// 判错有两个方向，后果不同但都严重。
//
// 少算：角色变了却判「没变」，GrantVersion 不推进——下游按版本判断授权是否
// 换过，于是旧版本下的授权被当成仍然有效，等于悄悄扩权。
// 多算：角色没变却判「变了」，每次确认都像换了权限，审计里全是假变更。
//
// 四个形状缺一不可，每种都能被一种偷懒写法骗过：
// 在末尾追加一个角色（长度不同、前缀全同）骗过「只比长度」或「只比前几项」；
// 等长但换一个成员骗过「只比长度」；同一集合换个顺序骗过「按位置比」；
// 少了角色骗过「只检查新角色是不是旧的超集」。
func TestConfirmDetectsRoleChangesButIgnoresOrdering(t *testing.T) {
	service, _ := newConsentFixture(t)
	root := t.TempDir()

	confirm := func(roles []Role, revision uint64) Document {
		t.Helper()
		candidate, err := service.Prepare(consentProject, root, revision)
		if err != nil {
			t.Fatalf("prepare: %v", err)
		}
		document, err := service.Confirm(consentProject, candidate.Token, roles, false, revision)
		if err != nil {
			t.Fatalf("confirm %v: %v", roles, err)
		}
		return document
	}
	version := func(document Document) uint64 {
		t.Helper()
		return document.Projects[consentProject].GrantVersion
	}

	first := confirm([]Role{RolePlanner}, 1)
	if got := version(first); got != 1 {
		t.Fatalf("first grant version = %d, want 1", got)
	}

	// Appending a role at the end: only the length differs, every prefix matches.
	appended := confirm([]Role{RolePlanner, RoleReviewer}, first.Revision)
	if got := version(appended); got != 2 {
		t.Fatalf("appending a role left grant version at %d; a stale-version reader would treat the old scope as current", got)
	}

	// Same length, different member: a length check alone cannot see this.
	swapped := confirm([]Role{RolePlanner, RoleExecutor}, appended.Revision)
	if got := version(swapped); got != 3 {
		t.Fatalf("swapping a role of the same length left grant version at %d", got)
	}

	// Same set in another order: the normalizer sorts, so this is not a change.
	reordered := confirm([]Role{RoleExecutor, RolePlanner}, swapped.Revision)
	if got := version(reordered); got != 3 {
		t.Fatalf("reordering roles advanced grant version to %d; an audit reader would see a change that never happened", got)
	}
	roles := reordered.Projects[consentProject].Roles
	if len(roles) != 2 || roles[0] != RolePlanner || roles[1] != RoleExecutor {
		t.Fatalf("roles were not normalized to a stable order: %v", roles)
	}

	// Dropping a role is a change too.
	narrowed := confirm([]Role{RoleExecutor}, reordered.Revision)
	if got := version(narrowed); got != 4 {
		t.Fatalf("dropping a role left grant version at %d", got)
	}
}
