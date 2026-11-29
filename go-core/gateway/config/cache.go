package config

import "agentisland.local/core/gateway"

// Cache config block. Off unless declared: a cache changes what a caller sees,
// so it must be a deliberate choice.
type Cache struct {
	Enabled        bool `yaml:"enabled"`
	MaxEntries     int  `yaml:"max_entries,omitempty"`
	MaxAnswerBytes int  `yaml:"max_answer_bytes,omitempty"`
}

// Policy turns the block into the decision shape the gateway uses.
func (c Cache) Policy() gateway.CachePolicy {
	return gateway.CachePolicy{Enabled: c.Enabled, MaxEntries: c.MaxEntries, MaxAnswerBytes: c.MaxAnswerBytes}
}
