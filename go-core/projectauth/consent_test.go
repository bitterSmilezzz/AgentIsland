//go:build darwin && cgo

package projectauth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const consentProject = "30000000-0000-4000-8000-000000000091"

func newConsentFixture(t *testing.T) (*ConsentService, string) {
	t.Helper()
	store, _ := testStore(t)
	if _, err := store.update(0, false, func(d *Document) (bool, error) {
		d.Epoch = policyEpoch
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	return NewConsentService(store), store.path
}

func TestConsentGrantViewRevokeAndHistory(t *testing.T) {
	service, _ := newConsentFixture(t)
	root := t.TempDir()
	candidate, err := service.Prepare(consentProject, root, 1)
	if err != nil || candidate.Token == "" || candidate.ExpectedPolicyRevision != 1 {
		t.Fatalf("prepare: %+v %v", candidate, err)
	}
	view, err := service.View(consentProject)
	if err != nil || view.Status != StatusNotAuthorized {
		t.Fatalf("pre-confirm view: %+v %v", view, err)
	}
	document, err := service.Confirm(consentProject, candidate.Token, []Role{RolePlanner, RoleReviewer}, false, 1)
	if err != nil || document.Revision != 2 {
		t.Fatalf("confirm: %+v %v", document, err)
	}
	grant := document.Projects[consentProject]
	if !grant.Enabled || grant.GrantVersion != 1 || grant.HistoryPolicyVersion != 1 || len(grant.Roles) != 2 {
		t.Fatalf("grant: %+v", grant)
	}
	view, err = service.View(consentProject)
	if err != nil || view.Status != StatusAuthorized || view.RootPath == nil || len(view.Roles) != 2 {
		t.Fatalf("authorized view: %+v %v", view, err)
	}
	if _, err := service.SetHistory(consentProject, true, 2); err != nil {
		t.Fatal(err)
	}
	document, err = service.Revoke(consentProject, 3)
	if err != nil || document.Projects[consentProject].Enabled || document.Projects[consentProject].HistoryPolicyVersion != 3 {
		t.Fatalf("revoke: %+v %v", document, err)
	}
	view, err = service.View(consentProject)
	if err != nil || view.Status != StatusNotAuthorized || view.RootPath != nil {
		t.Fatalf("revoked view: %+v %v", view, err)
	}
}

func TestConsentCandidateIsOneShotAndBound(t *testing.T) {
	service, _ := newConsentFixture(t)
	root := t.TempDir()
	candidate, err := service.Prepare(consentProject, root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{RoleExecutor}, false, 2); err != ErrConsentMismatch {
		t.Fatalf("wrong revision accepted: %v", err)
	}
	candidate, err = service.Prepare(consentProject, root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{RoleExecutor}, false, 1); err != nil {
		t.Fatalf("correct confirmation: %v", err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{RoleExecutor}, false, 1); err != ErrConsentMissing {
		t.Fatalf("candidate was reusable: %v", err)
	}
	if _, err := service.Confirm(consentProject, "missing", []Role{RoleExecutor}, false, 1); err != ErrConsentMissing {
		t.Fatalf("missing candidate accepted: %v", err)
	}
}

func TestConsentCandidateExpires(t *testing.T) {
	service, _ := newConsentFixture(t)
	service.now = func() time.Time { return time.Now().Add(-CandidateTTL - time.Second) }
	candidate, err := service.Prepare(consentProject, t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	service.now = time.Now
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{RoleExecutor}, false, 1); err != ErrConsentExpired {
		t.Fatalf("expired candidate accepted: %v", err)
	}
}

func TestConsentRefusesReplacementAndInvalidRoles(t *testing.T) {
	service, _ := newConsentFixture(t)
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	candidate, err := service.Prepare(consentProject, root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, nil, false, 1); err != ErrInvalidRoles {
		t.Fatalf("empty roles accepted: %v", err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{"admin"}, false, 1); err != ErrInvalidRoles {
		t.Fatalf("unknown role accepted: %v", err)
	}
	candidate, err = service.Prepare(consentProject, root, 1)
	if err != nil {
		t.Fatal(err)
	}
	replacement := root + "-new"
	if err := os.Rename(root, replacement); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Confirm(consentProject, candidate.Token, []Role{RoleExecutor}, false, 1); err != ErrRootChanged {
		t.Fatalf("replacement directory accepted: %v", err)
	}
}

func TestConcurrentConsentUsesOnePolicyRevision(t *testing.T) {
	service, _ := newConsentFixture(t)
	store := service.store
	other := NewConsentService(&Store{path: store.path, anchor: store.anchor})
	root := t.TempDir()
	services := []*ConsentService{service, other}
	candidates := make([]Candidate, len(services))
	for index, handle := range services {
		candidate, err := handle.Prepare(consentProject, root, 1)
		if err != nil {
			t.Fatal(err)
		}
		candidates[index] = candidate
	}
	results := make(chan error, len(services))
	for index, handle := range services {
		go func() {
			_, err := handle.Confirm(consentProject, candidates[index].Token, []Role{RolePlanner}, false, 1)
			results <- err
		}()
	}
	conflicts, successes := 0, 0
	for range services {
		switch err := <-results; err {
		case ErrChanged:
			conflicts++
		case nil:
			successes++
		default:
			t.Fatal(err)
		}
	}
	if conflicts != 1 || successes != 1 {
		t.Fatalf("confirmation results: successes=%d conflicts=%d", successes, conflicts)
	}
}

func TestUnanchoredViewHidesGrantDetails(t *testing.T) {
	store, _ := testStore(t)
	if err := os.WriteFile(store.path, []byte(rustPolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewConsentService(store)
	view, err := service.View(projectID)
	if err != nil || !view.PolicyAnchorMissing || view.Status != StatusRequiresReconfirmation || view.PolicyRevision != 17 || view.RootPath != nil || len(view.Roles) != 0 || view.GrantVersion != nil || view.HistoryPolicyVersion != nil || view.HistoryCaptureEnabled {
		t.Fatalf("unanchored projection: %+v, %v", view, err)
	}
	if _, err := service.HasEnabledGrant(projectID); err != ErrAnchorMissing {
		t.Fatalf("unanchored deletion check: %v", err)
	}
}
