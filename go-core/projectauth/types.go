package projectauth

import "errors"

const (
	FormatVersion       = 2
	LegacyFormatVersion = 1
	MaxProjects         = 10000
)

// Role names one authorized managed-run operation.
type Role string

const (
	RolePlanner  Role = "planner"
	RoleExecutor Role = "executor"
	RoleReviewer Role = "reviewer"
)

func (r Role) Valid() bool {
	return r == RolePlanner || r == RoleExecutor || r == RoleReviewer
}

// RootIdentity pins one canonical project directory to its filesystem identity.
type RootIdentity struct {
	CanonicalPath string   `json:"canonical_path"`
	Platform      string   `json:"platform"`
	VolumeID      uint64   `json:"volume_id"`
	FileID        [16]byte `json:"file_id"`
}

// Grant is the local policy for one project.
type Grant struct {
	Root                  *RootIdentity `json:"root"`
	Enabled               bool          `json:"enabled"`
	GrantVersion          uint64        `json:"grant_version"`
	HistoryCaptureEnabled bool          `json:"history_capture_enabled"`
	HistoryPolicyVersion  uint64        `json:"history_policy_version"`
	Roles                 []Role        `json:"roles"`
}

// Document is the credential-anchored on-disk authorization policy.
type Document struct {
	FormatVersion int              `json:"format_version"`
	Epoch         string           `json:"epoch"`
	Revision      uint64           `json:"revision"`
	Projects      map[string]Grant `json:"projects"`
}

// Status is the effective authorization of one project.
type Status string

const (
	StatusNotAuthorized          Status = "not_authorized"
	StatusAuthorized             Status = "authorized"
	StatusRequiresReconfirmation Status = "requires_reconfirmation"
)

// View is the settings-safe snapshot returned to the UI.
type View struct {
	ProjectID             string  `json:"projectId"`
	PolicyRevision        uint64  `json:"policyRevision"`
	Status                Status  `json:"status"`
	PolicyAnchorSupported bool    `json:"policyAnchorSupported"`
	PolicyAnchorMissing   bool    `json:"policyAnchorMissing"`
	RootPath              *string `json:"rootPath"`
	Roles                 []Role  `json:"roles"`
	HistoryCaptureEnabled bool    `json:"historyCaptureEnabled"`
	GrantVersion          *uint64 `json:"grantVersion"`
	HistoryPolicyVersion  *uint64 `json:"historyPolicyVersion"`
}

// Candidate is a one-time consent preview.
type Candidate struct {
	Token                  string `json:"token"`
	ProjectID              string `json:"projectId"`
	CanonicalPath          string `json:"canonicalPath"`
	ExpectedPolicyRevision uint64 `json:"expectedPolicyRevision"`
}

var (
	ErrUnsupported       = errors.New("project_policy_unsupported_format")
	ErrCorrupt           = errors.New("project_policy_corrupt")
	ErrChanged           = errors.New("project_policy_revision_conflict")
	ErrInvalidProject    = errors.New("invalid_project_id")
	ErrInvalidRoles      = errors.New("invalid_project_roles")
	ErrAnchorUnavailable = errors.New("project_policy_anchor_unavailable")
	ErrAnchorMissing     = errors.New("project_policy_anchor_missing")
	ErrAnchorMismatch    = errors.New("project_policy_anchor_mismatch")
	ErrAnchorRecovery    = errors.New("project_policy_anchor_recovery_required")
	ErrPolicyIO          = errors.New("project_policy_io_error")
	ErrPolicySymlink     = errors.New("project_policy_symlink")
	ErrPolicyFileType    = errors.New("project_policy_invalid_file_type")
	ErrPolicyPermissions = errors.New("project_policy_permissions")
	ErrPolicyCapacity    = errors.New("project_policy_capacity")
	ErrPolicyVersion     = errors.New("project_policy_version_exhausted")
	ErrUnknownProject    = errors.New("unknown_project")
	ErrNotAuthorized     = errors.New("project_not_authorized")
	ErrConsentMissing    = errors.New("project_consent_candidate_missing")
	ErrConsentExpired    = errors.New("project_consent_candidate_expired")
	ErrConsentMismatch   = errors.New("project_consent_candidate_mismatch")
	ErrConsentCapacity   = errors.New("project_consent_candidate_capacity")
	ErrRootInvalid       = errors.New("project_root_invalid")
	ErrRootMissing       = errors.New("project_root_missing")
	ErrRootSymlink       = errors.New("project_root_symlink")
	ErrRootNotDirectory  = errors.New("project_root_not_directory")
	ErrRootChanged       = errors.New("project_root_changed")
	ErrRootUnavailable   = errors.New("project_root_unavailable")
	ErrRootUnsupported   = errors.New("project_root_identity_unsupported")
)

func validUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	for i, c := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
