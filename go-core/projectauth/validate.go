package projectauth

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"
)

const maxPolicyBytes = 1 << 20

// DefaultDocument is the unpublished empty policy.
func DefaultDocument() Document {
	return Document{FormatVersion: FormatVersion, Projects: map[string]Grant{}}
}

// Decode reads the v2 policy used with a system credential anchor.
func Decode(body []byte, allowUnpublished bool) (Document, error) {
	document, err := decodeDocument(body, false)
	if err != nil {
		return Document{}, err
	}
	if err := document.Validate(allowUnpublished); err != nil {
		return Document{}, err
	}
	return document, nil
}

// decodeUnanchored reads an existing policy for explicit reconfirmation. Its
// grants cannot be used until the user issues new grants under a fresh epoch.
func decodeUnanchored(body []byte) (Document, error) {
	document, err := decodeDocument(body, true)
	if err != nil {
		return Document{}, err
	}
	if document.FormatVersion == FormatVersion {
		err = document.Validate(false)
	} else if document.Revision == 0 || len(document.Projects) > MaxProjects {
		err = ErrCorrupt
	} else {
		err = document.validateProjects()
	}
	if err != nil {
		return Document{}, err
	}
	return document, nil
}

func decodeDocument(body []byte, allowLegacy bool) (Document, error) {
	if len(body) > maxPolicyBytes || !utf8.Valid(body) {
		return Document{}, ErrCorrupt
	}
	fields, err := jsonObject(body)
	if err != nil {
		return Document{}, err
	}
	var version int
	if err := json.Unmarshal(fields["format_version"], &version); err != nil {
		return Document{}, ErrUnsupported
	}
	if version != FormatVersion && !(allowLegacy && version == LegacyFormatVersion) {
		return Document{}, ErrUnsupported
	}
	if !exactFields(fields, []string{"format_version", "revision", "projects"}, "epoch") || string(fields["epoch"]) == "null" {
		return Document{}, ErrCorrupt
	}
	projects, err := jsonObject(fields["projects"])
	if err != nil || len(projects) > MaxProjects {
		return Document{}, ErrCorrupt
	}
	for _, raw := range projects {
		if err := checkGrantShape(raw); err != nil {
			return Document{}, err
		}
	}
	var document Document
	if err := json.Unmarshal(body, &document); err != nil {
		return Document{}, ErrCorrupt
	}
	return document, nil
}

func checkGrantShape(body []byte) error {
	fields, err := jsonObject(body)
	if err != nil || !exactFields(fields, []string{"enabled", "grant_version", "history_capture_enabled", "history_policy_version", "roles"}, "root") {
		return ErrCorrupt
	}
	raw := fields["root"]
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	root, err := jsonObject(raw)
	if err != nil || !exactFields(root, []string{"canonical_path", "platform", "volume_id", "file_id"}) || !validByteArray(root["file_id"], 16) {
		return ErrCorrupt
	}
	return nil
}

// Validate checks the v2 policy shape without inspecting the filesystem.
func (d Document) Validate(allowUnpublished bool) error {
	if d.FormatVersion != FormatVersion {
		return ErrUnsupported
	}
	if len(d.Projects) > MaxProjects || (d.Revision == 0 && !allowUnpublished) {
		return ErrCorrupt
	}
	if d.Revision == 0 {
		if d.Epoch != "" || len(d.Projects) != 0 {
			return ErrCorrupt
		}
	} else if !validUUID(d.Epoch) {
		return ErrCorrupt
	}
	return d.validateProjects()
}

func (d Document) validateProjects() error {
	for projectID, grant := range d.Projects {
		if !validUUID(projectID) || grant.GrantVersion == 0 || grant.HistoryPolicyVersion == 0 {
			return ErrCorrupt
		}
		if !grant.Enabled {
			if grant.Root != nil || len(grant.Roles) != 0 || grant.HistoryCaptureEnabled {
				return ErrCorrupt
			}
			continue
		}
		if grant.Root == nil || !policyPathIsAbsolute(grant.Root.CanonicalPath) || strings.ContainsRune(grant.Root.CanonicalPath, 0) || grant.Root.Platform != "macos" || len(grant.Roles) == 0 {
			return ErrCorrupt
		}
		roles := map[Role]bool{}
		for _, role := range grant.Roles {
			if !role.Valid() || roles[role] {
				return ErrCorrupt
			}
			roles[role] = true
		}
	}
	return nil
}

// policyPathIsAbsolute reads a recorded root under the macOS contract, not the
// host's. A grant always names platform "macos", so its path must be judged with
// POSIX rules on every build: filepath.IsAbs reports /private/tmp/example-project
// as relative on Windows, which would reject a policy this Mac considers valid.
func policyPathIsAbsolute(canonicalPath string) bool {
	return path.IsAbs(canonicalPath)
}

// VerifyCurrent confirms that the recorded root is still the same directory.
func (r RootIdentity) VerifyCurrent() error {
	current, err := CaptureRoot(r.CanonicalPath)
	if err != nil {
		return err
	}
	if current != r {
		return ErrRootChanged
	}
	return nil
}
