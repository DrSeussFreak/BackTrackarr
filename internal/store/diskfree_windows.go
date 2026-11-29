//go:build windows

package store

func diskFree(string) int64 { return -1 }
