// Package mcp wires the annotation tool surface onto the official MCP Go SDK
// over Streamable HTTP. It ports the C# tool surface (src/MCP/Tools) that
// matters for the annotation layer: take_screenshot, draw_overlay,
// remove_overlay, list_overlays, get_display_info, set_clipboard,
// get_clipboard. Connection-management tools stay on the C# server until the
// management API ports (task 4 follow-up).
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/capture"
	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/overlay"
	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/store"
)

// Deps are the services tool handlers need.
type Deps struct {
	Overlays *overlay.Service
	// Store backs the connection-management tools; nil disables them.
	Store store.Store
	// ClipboardBridgeURL is the optional Rust clipboard-bridge base URL.
	ClipboardBridgeURL string
}

func textResult(s string) (*sdk.CallToolResult, error) {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}, nil
}

func decodeArgs(req *sdk.CallToolRequest, out any) error {
	if len(req.Params.Arguments) == 0 {
		return nil
	}
	return json.Unmarshal(req.Params.Arguments, out)
}

// NewServer builds the MCP server with the annotation tools registered.
func NewServer(d *Deps) *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: "overlay-companion-mcp", Version: "0.1.0"}, nil)
	if d.Store != nil {
		RegisterConnectionTools(srv, d.Store)
	}

	srv.AddTool(&sdk.Tool{
		Name:        "take_screenshot",
		Description: "Take a screenshot of the screen or a specific region",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"x":      map[string]any{"type": "integer", "description": "X coordinate of the region (optional)"},
			"y":      map[string]any{"type": "integer", "description": "Y coordinate of the region (optional)"},
			"width":  map[string]any{"type": "integer", "description": "Width of the region (optional)"},
			"height": map[string]any{"type": "integer", "description": "Height of the region (optional)"},
		}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			X, Y, Width, Height int
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		shot, err := capture.Capture(a.X, a.Y, a.Width, a.Height)
		if err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(map[string]any{"width": shot.Width, "height": shot.Height})
		return &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.ImageContent{Data: shot.PNG, MIMEType: "image/png"},
			&sdk.TextContent{Text: string(payload)},
		}}, nil
	})

	srv.AddTool(&sdk.Tool{
		Name:        "draw_overlay",
		Description: "Draw an overlay box on the screen",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"x":             map[string]any{"type": "integer"},
			"y":             map[string]any{"type": "integer"},
			"width":         map[string]any{"type": "integer"},
			"height":        map[string]any{"type": "integer"},
			"color":         map[string]any{"type": "string", "description": "Hex color, e.g. #FF0000"},
			"opacity":       map[string]any{"type": "number", "description": "0.0 to 1.0"},
			"id":            map[string]any{"type": "string", "description": "Unique identifier (optional)"},
			"monitor_index": map[string]any{"type": "integer", "description": "0 = primary"},
			"label":         map[string]any{"type": "string"},
			"actor":         map[string]any{"type": "string", "description": "'interior' or 'exterior'; must match active owner"},
		}, "required": []string{"x", "y", "width", "height"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			X, Y, Width, Height int
			Color               string
			Opacity             float64
			ID                  string
			MonitorIndex        int `json:"monitor_index"`
			Label               string
			Actor               string
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		if a.Color == "" {
			a.Color = "#FF0000"
		}
		if a.Opacity == 0 {
			a.Opacity = 0.5
		}
		if err := d.Overlays.EnsureAllowed("draw_overlay"); err != nil {
			return nil, err
		}
		caller := overlay.ParseActor(a.Actor)
		if !d.Overlays.CanWrite(caller) {
			return nil, fmt.Errorf("display is owned by the '%s' agent. Switch ownership before drawing overlays", d.Overlays.ActiveActor())
		}
		mons := capture.Monitors()
		if a.MonitorIndex < 0 || a.MonitorIndex >= len(mons) {
			return nil, fmt.Errorf("monitor %d not found", a.MonitorIndex)
		}
		el := d.Overlays.Draw(overlay.Element{
			ID: a.ID, X: a.X, Y: a.Y, Width: a.Width, Height: a.Height,
			Color: a.Color, Opacity: a.Opacity, Label: a.Label,
			Monitor: a.MonitorIndex, Actor: string(caller), ClickThru: true,
		})
		out, _ := json.Marshal(map[string]any{"ok": true, "overlay_id": el.ID})
		return textResult(string(out))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "remove_overlay",
		Description: "Remove an overlay by id",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"id": map[string]any{"type": "string"},
		}, "required": []string{"id"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		if err := d.Overlays.EnsureAllowed("remove_overlay"); err != nil {
			return nil, err
		}
		out, _ := json.Marshal(map[string]any{"ok": d.Overlays.Remove(a.ID), "overlay_id": a.ID})
		return textResult(string(out))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "list_overlays",
		Description: "List active overlays",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		out, _ := json.Marshal(d.Overlays.List())
		return textResult(string(out))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "get_display_info",
		Description: "Get connected display geometry",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		mons := capture.Monitors()
		out, _ := json.Marshal(map[string]any{"displays": mons, "primary": mons[0]})
		return textResult(string(out))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "set_clipboard",
		Description: "Copy text to the clipboard (Rust bridge when configured, else local wl-copy/xclip)",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"text": map[string]any{"type": "string"},
		}, "required": []string{"text"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			Text string `json:"text"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		if err := d.Overlays.EnsureAllowed("set_clipboard"); err != nil {
			return nil, err
		}
		if err := setClipboard(ctx, d.ClipboardBridgeURL, a.Text); err != nil {
			return nil, err
		}
		out, _ := json.Marshal(map[string]any{"ok": true})
		return textResult(string(out))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "get_clipboard",
		Description: "Read the current clipboard text",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		text, err := getClipboard(ctx, d.ClipboardBridgeURL)
		if err != nil {
			return nil, err
		}
		out, _ := json.Marshal(map[string]any{"text": text})
		return textResult(string(out))
	})

	return srv
}

func setClipboard(ctx context.Context, bridgeURL, text string) error {
	if bridgeURL != "" {
		body, _ := json.Marshal(map[string]any{"text": text, "apiKey": os.Getenv("CLIPBOARD_BRIDGE_API_KEY")})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridgeURL+"/clipboard", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				defer resp.Body.Close()
				if resp.StatusCode < 300 {
					return nil
				}
			}
		}
	}
	for _, c := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Stdin = bytes.NewBufferString(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no clipboard backend available (bridge %q unreachable, no wl-copy/xclip)", bridgeURL)
}

func getClipboard(ctx context.Context, bridgeURL string) (string, error) {
	if bridgeURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, bridgeURL+"/clipboard", nil)
		if err == nil {
			if key := os.Getenv("CLIPBOARD_BRIDGE_API_KEY"); key != "" {
				req.Header.Set("X-API-Key", key)
			}
			if resp, err := http.DefaultClient.Do(req); err == nil {
				defer resp.Body.Close()
				var v struct {
					Text string `json:"text"`
				}
				if json.NewDecoder(resp.Body).Decode(&v) == nil {
					return v.Text, nil
				}
			}
		}
	}
	for _, c := range [][]string{{"wl-paste", "--no-newline"}, {"xclip", "-selection", "clipboard", "-o"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
		if err == nil {
			return string(out), nil
		}
	}
	return "", fmt.Errorf("no clipboard backend available")
}
