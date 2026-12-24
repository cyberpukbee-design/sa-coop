package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func openBrowser(url string) {
	verb, _ := windows.UTF16PtrFromString("open")
	u, _ := windows.UTF16PtrFromString(url)
	windows.ShellExecute(0, verb, u, nil, nil, windows.SW_SHOWNORMAL)
}

func documents() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	if err != nil {
		return ""
	}
	return p
}

func screenSize() (int, int) {
	user := windows.NewLazySystemDLL("user32.dll")
	user.NewProc("SetProcessDPIAware").Call()
	w, _, _ := user.NewProc("GetSystemMetrics").Call(0)
	h, _, _ := user.NewProc("GetSystemMetrics").Call(1)
	if w == 0 || h == 0 {
		return 1280, 720
	}
	return int(w), int(h)
}
func gameCommand(exe string) *exec.Cmd { return exec.Command(exe) }
