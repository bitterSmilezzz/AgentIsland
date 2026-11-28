package uiassets

// SkillPicker is the user-invoked native directory chooser. A false chosen
// result means the user cancelled the panel.
type SkillPicker interface {
	PickDirectory(title, message string) (path string, chosen bool, err error)
}
