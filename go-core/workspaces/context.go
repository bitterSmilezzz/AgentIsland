package workspaces

import (
	"bytes"
	"encoding/json"
	"errors"
)

// CheckProfileContext requires the workspace list to still match the
// previewed revision and to still reference this profile.
func (s Store) CheckProfileContext(ctx JournalContext) error {
	list, err := s.List()
	if err != nil {
		return err
	}
	if list.Revision != ctx.ExpectedRevision {
		return errors.New("工作空间或档位引用已变化，请重新核对")
	}
	for _, workspace := range list.Items {
		if workspace.ID == ctx.ID && workspace.Draft.ProfileID != nil && *workspace.Draft.ProfileID == ctx.ProfileID {
			return nil
		}
	}
	return errors.New("工作空间或档位引用已变化，请重新核对")
}

// UnmarshalJSON requires the preview version even when that version is zero.
func (ctx *JournalContext) UnmarshalJSON(data []byte) error {
	type context JournalContext
	var fields struct {
		context
		ExpectedRevision *uint64 `json:"expected_revision"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil || fields.ExpectedRevision == nil {
		return errors.New("工作空间操作参数不完整或不受支持")
	}
	*ctx = JournalContext(fields.context)
	ctx.ExpectedRevision = *fields.ExpectedRevision
	return nil
}
