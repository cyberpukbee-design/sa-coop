//go:build !windows

package main

import (
	"os"
	"os/exec"
)

// Only for tests: the game runs on Windows.
func hideWindow(*exec.Cmd)             {}
func openBrowser(string)               {}
func documents() string                { return os.Getenv("SAPHONE_DOCS") }
func screenSize() (int, int)           { return 1920, 1080 }
func gameCommand(exe string) *exec.Cmd { return exec.Command(os.Getenv("SAPHONE_WINE"), exe) }
