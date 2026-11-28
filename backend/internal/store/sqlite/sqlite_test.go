package sqlite

import (
	"os"
	"testing"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/store"
)

func testSchema(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../../../infra/libsql/schema/001_init.sql")
	if err != nil {
		t.Skipf("canonical schema not available: %v", err)
	}
	return string(b)
}

func TestConnectionRoundTrip(t *testing.T) {
	db, err := Open(":memory:", testSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	saved, err := db.UpsertConnection("u1", store.ConnectionInput{
		Name: "vm", Host: "10.0.0.5", Port: 6901, Protocol: "kasmvnc",
	}, "", strptr("hash-1"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.GetConnection("u1", saved.ID)
	if err != nil || got == nil {
		t.Fatalf("get: %v %+v", err, got)
	}
	if got.PasswordHash != "hash-1" || got.Host != "10.0.0.5" {
		t.Fatalf("unexpected row: %+v", got)
	}
	if _, err := db.UpsertConnection("u1", store.ConnectionInput{Name: "vm2", Host: "10.0.0.6", Port: 6901, Protocol: "kasmvnc"}, saved.ID, nil); err != nil {
		t.Fatal(err)
	}
	kept, _ := db.GetConnection("u1", saved.ID)
	if kept.PasswordHash != "hash-1" || kept.Name != "vm2" {
		t.Fatalf("hash should be preserved on nil-hash upsert: %+v", kept)
	}
	list, err := db.ListConnections("u1")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if err := db.SetActiveConnection("u1", saved.ID); err != nil {
		t.Fatal(err)
	}
	active, _ := db.GetConnection("u1", saved.ID)
	if !active.Active {
		t.Fatal("expected active flag")
	}
	if err := db.TouchLastConnected("u1", saved.ID); err != nil {
		t.Fatal(err)
	}
	ok, err := db.DeleteConnection("u1", saved.ID)
	if err != nil || !ok {
		t.Fatalf("delete: %v %v", err, ok)
	}
}

func TestConfigAndAudit(t *testing.T) {
	db, err := Open(":memory:", testSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetConfig("general.theme", `{"mode":"dark"}`, "general", "tester"); err != nil {
		t.Fatal(err)
	}
	v, ok, err := db.GetConfig("general.theme")
	if err != nil || !ok || v != `{"mode":"dark"}` {
		t.Fatalf("get: %v %v %q", err, ok, v)
	}
	if _, ok, _ := db.GetConfig("missing.key"); ok {
		t.Fatal("expected missing key")
	}
	if err := db.AppendAudit("u1", "user", "auth.login.success", "127.0.0.1", `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
}

func strptr(s string) *string { return &s }
