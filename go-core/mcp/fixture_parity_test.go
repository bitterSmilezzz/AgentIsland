package mcp

type wireDraft struct {
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	Transport Transport `json:"transport"`
}

type wirePreview struct {
	Revision          string     `json:"revision"`
	PlanID            string     `json:"plan_id"`
	Name              string     `json:"name"`
	Action            string     `json:"action"`
	Before            *wireDraft `json:"before"`
	After             *wireDraft `json:"after"`
	PreservesAdvanced bool       `json:"preserves_advanced"`
}

type wireOperation struct {
	Kind    string     `json:"kind"`
	Config  *wireDraft `json:"config"`
	Replace bool       `json:"replace"`
	Name    string     `json:"name"`
	Enabled bool       `json:"enabled"`
}

func (w *wireDraft) toDraft() *Draft {
	return &Draft{Name: w.Name, Enabled: w.Enabled, Transport: w.Transport}
}

func (p *wirePreview) toPreview() Preview {
	var before, after *Draft
	if p.Before != nil {
		before = p.Before.toDraft()
	}
	if p.After != nil {
		after = p.After.toDraft()
	}
	return Preview{Revision: p.Revision, PlanID: p.PlanID, Name: p.Name, Action: p.Action, Before: before, After: after, PreservesAdvanced: p.PreservesAdvanced}
}

func (w wireOperation) operation() Operation {
	operation := Operation{Kind: w.Kind, Name: w.Name, Enabled: w.Enabled, Replace: w.Replace}
	if w.Config != nil {
		operation.Config = w.Config.toDraft()
	}
	return operation
}
