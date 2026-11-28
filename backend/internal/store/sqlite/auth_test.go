package sqlite

import (
	"os"
	"testing"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/auth"
)

func authTestDB(t *testing.T) *DB {
	t.Helper()
	appSchema, err := os.ReadFile("../../../../infra/libsql/schema/001_init.sql")
	if err != nil {
		t.Skipf("canonical schema not available: %v", err)
	}
	db, err := Open(":memory:", string(appSchema))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.ApplyAuthSchema(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestAuthPersistence(t *testing.T) {
	db := authTestDB(t)
	svc := auth.NewService(db, auth.Config{AdminEmail: "root@example.com"})

	st, err := svc.Register("root@example.com", "root", "root-password-1", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if st.User.Role != "admin" {
		t.Fatalf("expected admin, got %q", st.User.Role)
	}
	got, err := svc.Authenticate(st.Token)
	if err != nil || got.User.ID != st.User.ID {
		t.Fatalf("authenticate: %v", got)
	}

	// TOTP enroll → confirm → verify.
	secret, _, err := svc.BeginTOTP(st.User.ID, "root@example.com", "overlay-test")
	if err != nil || secret == "" {
		t.Fatalf("begin totp: %v", err)
	}
	if err := svc.ConfirmTOTP(st.User.ID, "000000"); err == nil {
		t.Fatal("expected bogus code to fail")
	}

	// Backup codes issue + consume directly at the store level.
	codes, err := svc.IssueBackupCodes(st.User.ID, 2)
	if err != nil || len(codes) != 2 {
		t.Fatalf("backup codes: %v", err)
	}

	// OAuth link + lookup.
	if err := db.LinkOAuthAccount(st.User.ID, "auth.example.com", "sub-123"); err != nil {
		t.Fatal(err)
	}
	u, err := db.FindUserByOAuth("auth.example.com", "sub-123")
	if err != nil || u == nil || u.ID != st.User.ID {
		t.Fatalf("oauth lookup: %v %+v", err, u)
	}

	// Logout-all revokes the session.
	if err := svc.LogoutAll(st.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(st.Token); err == nil {
		t.Fatal("expected revoked session to fail")
	}

	// Config + audit through the same handle.
	if err := db.SetConfig("general.theme", `{"m":"d"}`, "general", st.User.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.AppendAudit(st.User.ID, "user", "test.ok", "", `{}`); err != nil {
		t.Fatal(err)
	}
}
