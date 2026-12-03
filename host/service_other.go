//go:build !windows

package main

func serviceCommand(string) bool { return false }
func serviceState() string       { return "" }
func rememberAppdata()           {}
func askServiceStart() bool      { return false }
