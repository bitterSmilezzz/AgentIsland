package config

import "errors"

// ErrNoLockPath reports a lock requested without a path to guard. It is a
// caller error, not a degraded mode: a lock that guards nothing would let two
// writers race while both believe they hold it.
var ErrNoLockPath = errors.New("config: lock path is required")
