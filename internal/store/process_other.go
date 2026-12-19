//go:build !unix && !windows

package store

func processGone(int) bool { return false }
