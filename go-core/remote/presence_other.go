//go:build !darwin || !cgo

package remote

func PresenceSignals() Presence { return Presence{} }
