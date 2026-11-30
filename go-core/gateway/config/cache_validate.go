package config

// validateCache reports a cache block whose bounds could not hold. A negative
// bound is refused rather than read as "unlimited".
func validateCache(cfg Config, add func(string, string)) {
	c := cfg.Cache
	if !c.Enabled {
		return
	}
	// An enabled cache with a zero entry bound stores nothing, so the switch
	// would be accepted and do nothing. A bound that cannot hold one entry is
	// refused instead: "on but empty" is not a state an operator can act on.
	if c.MaxEntries <= 0 {
		add("cache.max_entries", "must be > 0 when the cache is enabled; 0 stores nothing, so leave the cache disabled instead")
	}
	if c.MaxAnswerBytes < 0 {
		add("cache.max_answer_bytes", "must be >= 0; 0 means no size bound")
	}
}
