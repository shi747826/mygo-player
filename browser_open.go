package main

import (
	"net/url"
	"os/exec"
	"runtime"
)

// browserURL reports whether raw is a plain http(s) URL safe to hand to the OS.
func browserURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// openBrowser launches the system browser without waiting. Only http(s) URLs are accepted.
func openBrowser(raw string) {
	if !browserURL(raw) {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", raw)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	default:
		cmd = exec.Command("xdg-open", raw)
	}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}
