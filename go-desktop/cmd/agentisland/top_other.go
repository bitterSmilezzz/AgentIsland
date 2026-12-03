//go:build !darwin

package main

func newTopBoard(_, _, _ string) topBoard { return nil }
