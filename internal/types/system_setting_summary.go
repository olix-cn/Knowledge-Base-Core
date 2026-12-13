package types

// SystemSettingSummary is an assistant-safe projection using registry metadata.
type SystemSettingSummary struct {
	Key             string   `json:"key"                 `
	ValueJSON       string   `json:"value_json,omitempty"`
	ValueHidden     bool     `json:"value_hidden"        `
	ValueType       string   `json:"value_type"          `
	Category        string   `json:"category"            `
	Description     string   `json:"description"         `
	RequiresRestart bool     `json:"requires_restart"    `
	Enum            []string `json:"enum,omitempty"      `
}
