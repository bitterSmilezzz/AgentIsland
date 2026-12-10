package tasks

import (
	"errors"
	"path/filepath"
	"testing"
)

// ProjectDependenciesUpdate 是可达入口，但依赖校验的六条拒绝路径此前一次都没被触发过：
// 现有用例只走成功分支。拒绝原因直接面向用户，而它的 code 会被界面与调用方拿去分支，
// 所以每一条都必须稳定且可区分，不能一律落回 invalid_input。
func TestProjectDependencyRefusalsKeepTheirOwnCodes(t *testing.T) {
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	first, err := store.ProjectCreate("甲", 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.ProjectCreate("乙", first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	// ProjectCreate returns the whole document, so the new project is the last one.
	firstID := first.Projects[len(first.Projects)-1].ID
	secondID := second.Projects[len(second.Projects)-1].ID

	for _, tc := range []struct {
		name    string
		project string
		deps    []string
		code    string
		message string
	}{
		{"unknown dependency", firstID, []string{"missing"}, "unknown_dependency", "依赖项目不存在"},
		{"duplicate dependency", firstID, []string{secondID, secondID}, "duplicate_dependency", "依赖项目不能重复"},
		{"self dependency", firstID, []string{firstID}, "self_dependency", "项目不能依赖自己"},
		{"cycle", secondID, []string{firstID}, "dependency_cycle", "该依赖会形成循环"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 循环需要先有一条边：乙依赖甲，再让甲依赖乙。
			revision := second.Revision
			if tc.name == "cycle" {
				widened, err := store.ProjectDependenciesUpdate(firstID, []string{secondID}, revision)
				if err != nil {
					t.Fatalf("widening: %v", err)
				}
				revision = widened.Revision
			}
			_, err := store.ProjectDependenciesUpdate(tc.project, tc.deps, revision)
			if err == nil {
				t.Fatalf("%s must be refused", tc.name)
			}
			var refusal Error
			if !errors.As(err, &refusal) {
				t.Fatalf("%s returned %T, want a tasks.Error", tc.name, err)
			}
			if refusal.Code != tc.code {
				t.Errorf("%s code = %q, want %q", tc.name, refusal.Code, tc.code)
			}
			if refusal.Message != tc.message {
				t.Errorf("%s message = %q, want %q", tc.name, refusal.Message, tc.message)
			}
		})
	}
}

// 深度上限是 8 层：第 8 层允许，第 9 层必须拒。这条边界此前同样零覆盖，
// 而 off-by-one 在这个方向上不会以别的方式暴露。
func TestProjectDependencyDepthIsRefusedBeyondTheEighthLayer(t *testing.T) {
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := Store{Path: store.Path}.Load()
	if err != nil {
		t.Fatal(err)
	}
	revision := data.Revision
	ids := make([]string, 0, 10)
	for index := 0; index < 10; index++ {
		next, err := store.ProjectCreate("层", revision)
		if err != nil {
			t.Fatalf("create %d: %v", index, err)
		}
		ids = append(ids, next.Projects[len(next.Projects)-1].ID)
		revision = next.Revision
	}
	// 逐层串成链：ids[1] 依赖 ids[0]，依此类推。
	for index := 1; index < len(ids); index++ {
		updated, err := store.ProjectDependenciesUpdate(ids[index], []string{ids[index-1]}, revision)
		if err == nil {
			revision = updated.Revision
			continue
		}
		var refusal Error
		if !errors.As(err, &refusal) || refusal.Code != "dependency_depth_exceeded" {
			t.Fatalf("chain at layer %d: %v", index, err)
		}
		if index != 8 {
			t.Fatalf("depth was refused at layer %d, want the boundary at layer 8", index)
		}
		return
	}
	t.Fatal("a ten-layer chain must hit the depth limit")
}
