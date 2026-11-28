package auth

import (
	"strings"
	"testing"
)

// fakeStore is the minimal in-memory Store for service-level tests.
type fakeStore struct {
	users     map[string]*User
	hashes    map[string]string
	byEmail   map[string]string
	sessions  map[string]*Session
	hash2id   map[string]string
	totp      map[string]string
	confirmed map[string]bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		users: map[string]*User{}, hashes: map[string]string{},
		byEmail: map[string]string{}, sessions: map[string]*Session{},
		hash2id: map[string]string{}, totp: map[string]string{},
		confirmed: map[string]bool{},
	}
}

func (f *fakeStore) CreateUser(u *User, h string) error {
	if _, ok := f.byEmail[u.Email]; ok {
		return errExists
	}
	f.users[u.ID] = u
	f.hashes[u.ID] = h
	f.byEmail[u.Email] = u.ID
	return nil
}
func (f *fakeStore) FindUserByEmail(e string) (*User, string, error) {
	id, ok := f.byEmail[strings.ToLower(e)]
	if !ok {
		return nil, "", nil
	}
	return f.users[id], f.hashes[id], nil
}
func (f *fakeStore) FindUserByID(id string) (*User, error) { return f.users[id], nil }
func (f *fakeStore) UpdateUser(u *User) error              { f.users[u.ID] = u; return nil }
func (f *fakeStore) DeleteUser(id string) error {
	if u, ok := f.users[id]; ok {
		delete(f.byEmail, u.Email)
		delete(f.users, id)
	}
	return nil
}
func (f *fakeStore) CreateSession(s *Session, h, _ string) error {
	f.sessions[s.ID] = s
	f.hash2id[h] = s.ID
	return nil
}
func (f *fakeStore) FindSessionByHash(h string) (*Session, error) {
	return f.sessions[f.hash2id[h]], nil
}
func (f *fakeStore) DeleteSession(id string) error { delete(f.sessions, id); return nil }
func (f *fakeStore) DeleteUserSessions(uid string) error {
	for id, s := range f.sessions {
		if s.User.ID == uid {
			delete(f.sessions, id)
		}
	}
	return nil
}
func (f *fakeStore) SetTOTPSecret(uid, sec string, c bool) error {
	f.totp[uid] = sec
	f.confirmed[uid] = c
	return nil
}
func (f *fakeStore) GetTOTPSecret(uid string) (string, bool, error) {
	return f.totp[uid], f.confirmed[uid], nil
}
func (f *fakeStore) SetTOTPConfirmed(uid string) error               { f.confirmed[uid] = true; return nil }
func (f *fakeStore) AddBackupCodes(_ string, _ []string) error       { return nil }
func (f *fakeStore) UseBackupCode(_, _ string) (bool, error)         { return false, nil }
func (f *fakeStore) SavePasskey(_ string, _ PasskeyCredential) error { return nil }
func (f *fakeStore) ListPasskeys(_ string) ([]PasskeyCredential, error) {
	return nil, nil
}
func (f *fakeStore) UpdatePasskeySignCount(_ string, _ uint32) error { return nil }
func (f *fakeStore) LinkOAuthAccount(_, _, _ string) error           { return nil }
func (f *fakeStore) FindUserByOAuth(_, _ string) (*User, error)      { return nil, nil }

var errExists = errDup()

func errDup() error { return errDuplicate{} }

type errDuplicate struct{}

func (errDuplicate) Error() string { return "exists" }

func TestPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("correct-horse-12")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(h, "correct-horse-12") || VerifyPassword(h, "wrong") {
		t.Fatal("argon2id verify mismatch")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected 12-char minimum")
	}
}

func TestRegisterLoginSession(t *testing.T) {
	svc := NewService(newFakeStore(), Config{AdminEmail: "admin@example.com"})
	admin, err := svc.Register("admin@example.com", "admin", "admin-password-1", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if admin.User.Role != "admin" {
		t.Fatalf("expected admin role, got %q", admin.User.Role)
	}
	if admin.Token == "" {
		t.Fatal("expected raw token at creation")
	}
	got, err := svc.Authenticate(admin.Token)
	if err != nil || got.User.Email != "admin@example.com" {
		t.Fatalf("authenticate: %v", got)
	}
	if err := svc.Logout(got.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(admin.Token); err == nil {
		t.Fatal("expected revoked session to fail")
	}
	if _, err := svc.Login("admin@example.com", "nope-not-right", ""); err == nil {
		t.Fatal("expected bad password to fail")
	}
}
