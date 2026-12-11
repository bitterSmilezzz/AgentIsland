//go:build !darwin || !cgo

package main

const checkAvailable = false

func runCheck([]string) int { return 2 }
