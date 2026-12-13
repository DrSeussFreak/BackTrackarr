//go:build !linux

package main

// Outside Linux there is nothing to give up.
func dropRoot() error { return nil }
