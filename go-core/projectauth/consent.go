package projectauth

import (
	"sync"
	"time"
)

const (
	MaxCandidates = 32
	CandidateTTL  = 5 * time.Minute
)

// ConsentService holds one-shot directory choices between preview and
// confirmation. Nothing here grants permission by itself.
type ConsentService struct {
	store      *Store
	mu         sync.Mutex
	candidates map[string]pendingCandidate
	now        func() time.Time
}

type pendingCandidate struct {
	projectID string
	root      RootIdentity
	revision  uint64
	expiresAt time.Time
}

// NewConsentService uses the real clock and the given policy store.
func NewConsentService(store *Store) *ConsentService {
	return &ConsentService{store: store, candidates: map[string]pendingCandidate{}, now: time.Now}
}

// View reports only anchored grants. Untrusted files are never prefilled.
func (s *ConsentService) View(projectID string) (View, error) {
	if !validUUID(projectID) {
		return View{}, ErrInvalidProject
	}
	view := View{ProjectID: projectID, Status: StatusNotAuthorized, PolicyAnchorSupported: anchorSupported(), Roles: []Role{}}
	if !view.PolicyAnchorSupported {
		return view, nil
	}
	state, err := s.store.load()
	if err != nil {
		return View{}, err
	}
	view.PolicyRevision = state.document.Revision
	if state.unanchored {
		view.PolicyAnchorMissing = true
		if state.unanchoredEnabled[projectID] {
			view.Status = StatusRequiresReconfirmation
		}
		return view, nil
	}
	grant, ok := state.document.Projects[projectID]
	if !ok || !grant.Enabled || grant.Root == nil {
		return view, nil
	}
	path := grant.Root.CanonicalPath
	view.RootPath = &path
	view.Roles = append([]Role{}, grant.Roles...)
	view.HistoryCaptureEnabled = grant.HistoryCaptureEnabled
	version, policyVersion := grant.GrantVersion, grant.HistoryPolicyVersion
	view.GrantVersion, view.HistoryPolicyVersion = &version, &policyVersion
	if grant.Root.VerifyCurrent() != nil {
		view.Status = StatusRequiresReconfirmation
		return view, nil
	}
	view.Status = StatusAuthorized
	return view, nil
}

// HasEnabledGrant protects the task board from deleting an authorized project.
func (s *ConsentService) HasEnabledGrant(projectID string) (bool, error) {
	if !anchorSupported() {
		return false, nil
	}
	state, err := s.store.load()
	if err != nil {
		return false, err
	}
	if state.unanchored {
		return false, ErrAnchorMissing
	}
	return state.document.Projects[projectID].Enabled, nil
}

// Prepare pins a directory for one short-lived confirmation.
func (s *ConsentService) Prepare(projectID, rootPath string, expectedRevision uint64) (Candidate, error) {
	if !validUUID(projectID) {
		return Candidate{}, ErrInvalidProject
	}
	before, err := s.store.load()
	if err != nil {
		return Candidate{}, err
	}
	if before.document.Revision != expectedRevision {
		return Candidate{}, ErrChanged
	}
	root, err := CaptureRoot(rootPath)
	if err != nil {
		return Candidate{}, err
	}
	after, err := s.store.load()
	if err != nil {
		return Candidate{}, err
	}
	if after.document.Revision != expectedRevision {
		return Candidate{}, ErrChanged
	}
	if err := root.VerifyCurrent(); err != nil {
		return Candidate{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for token, candidate := range s.candidates {
		if !candidate.expiresAt.After(now) {
			delete(s.candidates, token)
		}
	}
	if len(s.candidates) >= MaxCandidates {
		return Candidate{}, ErrConsentCapacity
	}
	token, err := newEpoch()
	if err != nil {
		return Candidate{}, err
	}
	s.candidates[token] = pendingCandidate{projectID: projectID, root: root, revision: expectedRevision, expiresAt: now.Add(CandidateTTL)}
	return Candidate{Token: token, ProjectID: projectID, CanonicalPath: root.CanonicalPath, ExpectedPolicyRevision: expectedRevision}, nil
}

// Cancel drops a one-shot candidate without touching the policy.
func (s *ConsentService) Cancel(token string) {
	s.mu.Lock()
	delete(s.candidates, token)
	s.mu.Unlock()
}

// Confirm consumes a candidate and writes the grant under the policy lock.
func (s *ConsentService) Confirm(projectID, token string, roles []Role, history bool, expectedRevision uint64) (Document, error) {
	if len(roles) == 0 {
		return Document{}, ErrInvalidRoles
	}
	unique := map[Role]bool{}
	for _, role := range roles {
		if !role.Valid() || unique[role] {
			return Document{}, ErrInvalidRoles
		}
		unique[role] = true
	}
	normalized := make([]Role, 0, len(unique))
	for _, role := range []Role{RolePlanner, RoleExecutor, RoleReviewer} {
		if unique[role] {
			normalized = append(normalized, role)
		}
	}

	s.mu.Lock()
	candidate, ok := s.candidates[token]
	delete(s.candidates, token)
	s.mu.Unlock()
	if !ok {
		return Document{}, ErrConsentMissing
	}
	if !candidate.expiresAt.After(s.now()) {
		return Document{}, ErrConsentExpired
	}
	if candidate.projectID != projectID || candidate.revision != expectedRevision {
		return Document{}, ErrConsentMismatch
	}
	return s.store.update(expectedRevision, true, func(document *Document) (bool, error) {
		// Revalidate the pinned identity, never recapture a replacement path.
		if err := candidate.root.VerifyCurrent(); err != nil {
			return false, err
		}
		previous, exists := document.Projects[projectID]
		root := candidate.root
		grantChanged := !exists || !previous.Enabled || previous.Root == nil || *previous.Root != root || !sameRoles(previous.Roles, normalized)
		historyChanged := !exists || previous.HistoryCaptureEnabled != history
		grantVersion, historyVersion := uint64(1), uint64(1)
		if exists {
			grantVersion, historyVersion = previous.GrantVersion, previous.HistoryPolicyVersion
			if (grantChanged && grantVersion == ^uint64(0)) || (historyChanged && historyVersion == ^uint64(0)) {
				return false, ErrPolicyVersion
			}
			if grantChanged {
				grantVersion++
			}
			if historyChanged {
				historyVersion++
			}
		} else if history {
			historyVersion = 2
		}
		if !grantChanged && !historyChanged {
			return false, nil
		}
		document.Projects[projectID] = Grant{
			Root: &root, Enabled: true, GrantVersion: grantVersion,
			HistoryCaptureEnabled: history, HistoryPolicyVersion: historyVersion,
			Roles: normalized,
		}
		return true, nil
	})
}

// Revoke disables a project and bumps its grant version.
func (s *ConsentService) Revoke(projectID string, expectedRevision uint64) (Document, error) {
	if !validUUID(projectID) {
		return Document{}, ErrInvalidProject
	}
	return s.store.update(expectedRevision, false, func(document *Document) (bool, error) {
		grant, ok := document.Projects[projectID]
		if !ok {
			return false, ErrUnknownProject
		}
		if !grant.Enabled {
			return false, nil
		}
		if grant.GrantVersion == ^uint64(0) || (grant.HistoryCaptureEnabled && grant.HistoryPolicyVersion == ^uint64(0)) {
			return false, ErrPolicyVersion
		}
		grant.GrantVersion++
		if grant.HistoryCaptureEnabled {
			grant.HistoryPolicyVersion++
		}
		grant.Root = nil
		grant.Enabled = false
		grant.HistoryCaptureEnabled = false
		grant.Roles = []Role{}
		document.Projects[projectID] = grant
		return true, nil
	})
}

// SetHistory changes only the history policy for an already authorized project.
func (s *ConsentService) SetHistory(projectID string, enabled bool, expectedRevision uint64) (Document, error) {
	if !validUUID(projectID) {
		return Document{}, ErrInvalidProject
	}
	return s.store.update(expectedRevision, false, func(document *Document) (bool, error) {
		grant, ok := document.Projects[projectID]
		if !ok {
			return false, ErrUnknownProject
		}
		if !grant.Enabled {
			return false, ErrNotAuthorized
		}
		if enabled {
			if grant.Root == nil {
				return false, ErrCorrupt
			}
			if err := grant.Root.VerifyCurrent(); err != nil {
				return false, err
			}
		}
		if grant.HistoryCaptureEnabled == enabled {
			return false, nil
		}
		if grant.HistoryPolicyVersion == ^uint64(0) {
			return false, ErrPolicyVersion
		}
		grant.HistoryPolicyVersion++
		grant.HistoryCaptureEnabled = enabled
		document.Projects[projectID] = grant
		return true, nil
	})
}

func sameRoles(left, right []Role) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
