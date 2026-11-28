package mcp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/auth"
	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/store"
)

// Connection-management tools (CRUD + test + activate) over store.Store.
// Ports src/MCP/Tools/{List,Add,Test,Remove,SetActive}ConnectionTool.cs.
// User scoping: the caller user id arrives as the `user_id` argument
// (server-authenticated sessions attach it in the management layer; the Go
// MCP server is currently behind the same allowlist as the C# one).

func connectionToJSON(c *store.Connection) map[string]any {
	return map[string]any{
		"id": c.ID, "name": c.Name, "host": c.Host, "port": c.Port,
		"protocol": c.Protocol, "username": c.Username, "ssl": c.SSL,
		"description": c.Description, "active": c.Active,
	}
}

// RegisterConnectionTools adds the connection tools to srv.
func RegisterConnectionTools(srv *sdk.Server, st store.Store) {
	userParam := map[string]any{"type": "string", "description": "Calling user id (server-attached)"}

	srv.AddTool(&sdk.Tool{
		Name:        "list_connections",
		Description: "List saved VM connections for the calling user",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"user_id": userParam}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			UserID string `json:"user_id"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		list, err := st.ListConnections(a.UserID)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(list))
		for i := range list {
			out = append(out, connectionToJSON(&list[i]))
		}
		b, _ := json.Marshal(out)
		return textResult(string(b))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "add_connection",
		Description: "Save a new VM connection (password is Argon2id-hashed, never stored)",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"user_id":     userParam,
			"name":        map[string]any{"type": "string"},
			"host":        map[string]any{"type": "string"},
			"port":        map[string]any{"type": "integer"},
			"protocol":    map[string]any{"type": "string", "description": "kasmvnc, vnc, or rdp"},
			"username":    map[string]any{"type": "string"},
			"password":    map[string]any{"type": "string", "description": "Optional; stored as Argon2id hash only"},
			"description": map[string]any{"type": "string"},
			"ssl":         map[string]any{"type": "boolean"},
		}, "required": []string{"user_id", "name", "host", "port", "protocol"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			UserID      string `json:"user_id"`
			Name        string `json:"name"`
			Host        string `json:"host"`
			Port        int    `json:"port"`
			Protocol    string `json:"protocol"`
			Username    string `json:"username"`
			Password    string `json:"password"`
			Description string `json:"description"`
			SSL         bool   `json:"ssl"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		switch a.Protocol {
		case "kasmvnc", "vnc", "rdp":
		default:
			return nil, fmt.Errorf("protocol must be kasmvnc, vnc, or rdp")
		}
		if a.Protocol == "rdp" && a.Username == "" {
			return nil, fmt.Errorf("rdp connections require a username")
		}
		var hash *string
		if a.Password != "" {
			h, err := auth.HashPassword(a.Password)
			if err != nil {
				return nil, err
			}
			hash = &h
		}
		saved, err := st.UpsertConnection(a.UserID, store.ConnectionInput{
			Name: a.Name, Host: a.Host, Port: a.Port, Protocol: a.Protocol,
			Username: a.Username, Description: a.Description, SSL: a.SSL,
		}, "", hash)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(connectionToJSON(saved))
		return textResult(string(b))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "test_connection",
		Description: "Probe a saved connection target (TCP + HTTP for KasmVNC)",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"user_id": userParam,
			"id":      map[string]any{"type": "string", "description": "Connection id"},
		}, "required": []string{"user_id", "id"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			UserID string `json:"user_id"`
			ID     string `json:"id"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		c, err := st.GetConnection(a.UserID, a.ID)
		if err != nil || c == nil {
			return nil, fmt.Errorf("connection not found")
		}
		ok, msg, ms := probeTarget(ctx, c)
		b, _ := json.Marshal(map[string]any{"success": ok, "message": msg, "latencyMs": ms})
		return textResult(string(b))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "remove_connection",
		Description: "Delete a saved connection",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"user_id": userParam,
			"id":      map[string]any{"type": "string"},
		}, "required": []string{"user_id", "id"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			UserID string `json:"user_id"`
			ID     string `json:"id"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		ok, err := st.DeleteConnection(a.UserID, a.ID)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(map[string]any{"ok": ok})
		return textResult(string(b))
	})

	srv.AddTool(&sdk.Tool{
		Name:        "set_active_connection",
		Description: "Mark one connection as the active target",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"user_id": userParam,
			"id":      map[string]any{"type": "string"},
		}, "required": []string{"user_id", "id"}},
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var a struct {
			UserID string `json:"user_id"`
			ID     string `json:"id"`
		}
		if err := decodeArgs(req, &a); err != nil {
			return nil, err
		}
		if err := st.SetActiveConnection(a.UserID, a.ID); err != nil {
			return nil, fmt.Errorf("connection not found")
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "id": a.ID})
		return textResult(string(b))
	})
}

// probeTarget dials host:port and, for HTTP(S) protocols, issues a GET.
func probeTarget(ctx context.Context, c *store.Connection) (bool, string, int64) {
	t0 := time.Now()
	addr := fmt.Sprintf("%s:%d", c.Host, c.Port)
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false, fmt.Sprintf("tcp dial failed: %v", err), time.Since(t0).Milliseconds()
	}
	_ = conn.Close()
	if c.Protocol == "kasmvnc" {
		scheme := "http"
		if c.SSL {
			scheme = "https"
		}
		client := &http.Client{
			Timeout:   5 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // test probe against self-signed KasmVNC certs
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s://%s", scheme, addr), nil)
		if err != nil {
			return false, err.Error(), time.Since(t0).Milliseconds()
		}
		resp, err := client.Do(req)
		if err != nil {
			return false, fmt.Sprintf("http probe failed: %v", err), time.Since(t0).Milliseconds()
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 500 {
			return false, fmt.Sprintf("http status %d", resp.StatusCode), time.Since(t0).Milliseconds()
		}
	}
	return true, "reachable", time.Since(t0).Milliseconds()
}
