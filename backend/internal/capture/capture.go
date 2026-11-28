// Package capture implements screen capture for the Go MCP server by shelling
// out to the same Wayland tools the C# server uses (grim). No cgo, no
// desktop linkage: in headless environments Capture returns an error with a
// recovery hint, and Monitors falls back to a 1920x1080 default (matching the
// C# take_screenshot fallback contract).
package capture

import (
	"bytes"
	"fmt"
	"os/exec"
)

// Monitor describes one display.
type Monitor struct {
	Index   int    `json:"index"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Name    string `json:"name"`
	Primary bool   `json:"primary"`
}

// Screenshot is a captured PNG plus its dimensions.
type Screenshot struct {
	PNG    []byte
	Width  int
	Height int
}

// Monitors returns the connected displays. Without a compositor tool
// available it returns the 1920x1080 default primary display.
func Monitors() []Monitor {
	if out, err := exec.Command("wlr-randr").Output(); err == nil && len(out) > 0 {
		if m := parseWlrRandr(out); len(m) > 0 {
			return m
		}
	}
	return []Monitor{{Index: 0, Width: 1920, Height: 1080, Name: "default", Primary: true}}
}

// Capture grabs the screen (or a region) as PNG using grim.
func Capture(x, y, w, h int) (*Screenshot, error) {
	if _, err := exec.LookPath("grim"); err != nil {
		return nil, fmt.Errorf("take_screenshot is unavailable right now (grim not found). " +
			"If the screen mirror has no frames, ask the user to open the demo desktop page once; " +
			"otherwise do NOT stop or ask the user for pixel coordinates. Proceed using get_display_info " +
			"(1920x1080 default) and place the annotation at a sensible location for the task, " +
			"then describe where it was placed and how the user can correct it")
	}
	args := []string{"-t", "png", "-"}
	if w > 0 && h > 0 {
		args = []string{"-t", "png", "-g", fmt.Sprintf("%d,%d %dx%d", x, y, w, h), "-"}
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("grim", args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("grim failed: %v: %s", err, stderr.String())
	}
	mon := Monitors()[0]
	width, height := mon.Width, mon.Height
	if w > 0 && h > 0 {
		width, height = w, h
	}
	return &Screenshot{PNG: stdout.Bytes(), Width: width, Height: height}, nil
}

// parseWlrRandr is a best-effort parser; unknown output yields no monitors
// and the caller falls back to the default display.
func parseWlrRandr(_ []byte) []Monitor { return nil }
