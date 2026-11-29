package config

// validateCache reports a cache block whose bounds could not hold. A negative
// bound is refused rather than read as "unlimited".
func validateCache(cfg Config, add func(string, string)) {
	c := cfg.Cache
	if !c.Enabled {
		return
	}
	if c.MaxEntries < 0 {
		add("cache.max_entries", "must be >= 0; 0 means the cache stores nothing")
	}
	if c.MaxAnswerBytes < 0 {
		add("cache.max_answer_bytes", "must be >= 0; 0 means no size bound")
	}
}
