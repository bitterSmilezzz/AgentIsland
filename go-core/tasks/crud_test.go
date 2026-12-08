package tasks

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskAndProjectWritesRoundTripThroughTheDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.v1.json")
	store := WriteStore{Path: path}
	reader := Store{Path: path}
	code := func(err error) string {
		var taskErr Error
		if errors.As(err, &taskErr) {
			return taskErr.Code
		}
		return ""
	}

	project, err := store.ProjectCreate("  项目甲  ", 0)
	if err != nil {
		t.Fatalf("project create: %v", err)
	}
	if len(project.Projects) != 1 || project.Projects[0].Name != "项目甲" {
		t.Fatalf("the project name must be trimmed and stored: %+v", project.Projects)
	}
	projectID := project.Projects[0].ID

	created, err := store.Create("  任务甲  ", &projectID, project.Revision, 2)
	if err != nil {
		t.Fatalf("create into an existing project: %v", err)
	}
	if len(created.Tasks) != 1 {
		t.Fatalf("expected one task: %+v", created.Tasks)
	}
	task := created.Tasks[0]
	if task.Title != "任务甲" || task.ProjectID == nil || *task.ProjectID != projectID {
		t.Fatalf("the task must be trimmed and carry the requested project: %+v", task)
	}
	if task.Revision != 1 || task.CreatedMS != 2 || task.UpdatedMS != 2 {
		t.Fatalf("a new task starts at revision 1 with the creation time: %+v", task)
	}
	if created.Revision != project.Revision+1 {
		t.Fatalf("every write publishes a new document revision: %d -> %d", project.Revision, created.Revision)
	}

	missing := "00000000-0000-0000-0000-000000000000"
	if _, err := store.Create("任务乙", &missing, created.Revision, 3); code(err) != "not_found" {
		t.Fatalf("create into an unknown project: got %v, want not_found", err)
	}
	if data, err := reader.Load(); err != nil || len(data.Tasks) != 1 || data.Revision != created.Revision {
		t.Fatalf("a refused create must not be published: tasks=%d revision=%d err=%v", len(data.Tasks), data.Revision, err)
	}

	/* Update moves the task out of the project; the document must show that, not
	 * just the returned value. */
	updated, err := store.Update(task.ID, "任务甲改", nil, created.Revision, 4)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	stored, err := reader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Tasks) != 1 {
		t.Fatalf("update must not add or drop tasks: %+v", stored.Tasks)
	}
	got := stored.Tasks[0]
	if got.Title != "任务甲改" || got.ProjectID != nil || got.Revision != task.Revision+1 || got.UpdatedMS != 4 {
		t.Fatalf("the update must reach the file: %+v", got)
	}
	if stored.Revision != updated.Revision {
		t.Fatalf("the published revision must match the returned one: %d vs %d", stored.Revision, updated.Revision)
	}

	/* A second update with the pre-update revision is stale: it must be refused
	 * rather than reverting the rename. */
	if _, err := store.Update(task.ID, "任务甲", &projectID, created.Revision, 5); code(err) != "stale_revision" {
		t.Fatalf("stale update: got %v, want stale_revision", err)
	}

	/* Delete is refused while a task still belongs to the project, and again
	 * while another project depends on it. Both are the checks that keep the
	 * document self-consistent. */
	if _, err := store.Update(task.ID, "任务甲改", &projectID, updated.Revision, 6); err != nil {
		t.Fatalf("move back into the project: %v", err)
	}
	current, err := reader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProjectDelete(projectID, current.Revision); code(err) != "project_in_use" {
		t.Fatalf("delete a project that still owns a task: got %v, want project_in_use", err)
	}
	if data, err := reader.Load(); err != nil || len(data.Projects) != 1 {
		t.Fatalf("a refused project delete must not be published: %+v %v", data.Projects, err)
	}

	second, err := store.ProjectCreate("项目乙", current.Revision)
	if err != nil {
		t.Fatalf("second project: %v", err)
	}
	if _, err := store.ProjectDependenciesUpdate(second.Projects[1].ID, []string{projectID}, second.Revision); err != nil {
		t.Fatalf("dependency update: %v", err)
	}
	withDeps, err := reader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProjectDelete(projectID, withDeps.Revision); code(err) != "still_depended_on" {
		t.Fatalf("delete a project others depend on: got %v, want still_depended_on", err)
	}
	if _, err := store.ProjectDelete("00000000-0000-0000-0000-000000000001", withDeps.Revision); code(err) != "not_found" {
		t.Fatalf("delete an unknown project: got %v, want not_found", err)
	}

	/* Empty and oversized names are refused before anything is written. */
	for _, title := range []string{"   ", strings.Repeat("长", 501)} {
		if _, err := store.Create(title, nil, withDeps.Revision, 7); code(err) != "invalid_input" {
			t.Fatalf("create %q: got %v, want invalid_input", title, err)
		}
	}
	final, err := reader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Tasks) != 1 || len(final.Projects) != 2 || final.Revision != withDeps.Revision {
		t.Fatalf("refusals must leave the document untouched: tasks=%d projects=%d revision=%d", len(final.Tasks), len(final.Projects), final.Revision)
	}

	detached, err := store.Update(task.ID, "任务甲改", nil, final.Revision, 8)
	if err != nil {
		t.Fatal(err)
	}
	otherID := second.Projects[1].ID
	unlinked, err := store.ProjectDependenciesUpdate(otherID, nil, detached.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProjectDelete(projectID, unlinked.Revision); err != nil {
		t.Fatalf("delete an unused project: %v", err)
	}
	deleted, err := reader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Revision != unlinked.Revision+1 || len(deleted.Projects) != 1 || deleted.Projects[0].ID != otherID {
		t.Fatalf("delete must publish only the remaining project: %+v", deleted)
	}
	if len(deleted.Tasks) != 1 || deleted.Tasks[0].ID != task.ID || deleted.Tasks[0].ProjectID != nil {
		t.Fatalf("delete must preserve the detached task: %+v", deleted.Tasks)
	}
}
