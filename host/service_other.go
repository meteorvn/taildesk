//go:build !windows

package main

func serviceCommand(string) bool { return false }
func serviceState() string       { return "" }
