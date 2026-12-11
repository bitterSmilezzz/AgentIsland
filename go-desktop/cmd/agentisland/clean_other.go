//go:build !darwin || !cgo

package main

const cleanAvailable = false

func runClean([]string) int { return 2 }
