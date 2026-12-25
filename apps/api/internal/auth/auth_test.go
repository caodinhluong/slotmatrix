package auth

import (
	"strings"
	"testing"
	"time"
)

func TestHashAndVerifyPassword_UniqueSaltsAndMalformedInputs(t *testing.T) {
	h1, err := HashPassword("Admin@2026")
	if err != nil {
		t.Fatalf("hash error: %v", err)
	}
	h2, err := HashPassword("Admin@2026")
	if err != nil {
		t.Fatalf("hash error: %v", err)
	}
	if h1 == h2 {
		t.Fatal("expected unique random salt per hash")
	}
	if !VerifyPassword("Admin@2026", h1) || !VerifyPassword("Admin@2026", h2) {
		t.Fatal("expected valid passwords to verify")
	}
	if VerifyPassword("WrongPass", h1) {
		t.Fatal("expected wrong password to fail")
	}

	malformed := []string{
		"",
		"not-a-hash",
		"bcrypt$10$aa$bb",
		"pbkdf2_sha256$bad$aa$bb",
		"pbkdf2_sha256$0$aa$bb",
		"pbkdf2_sha256$10000$zzzz$0000",
		"pbkdf2_sha256$10000$aabb$ccdd",
	}
	for _, bad := range malformed {
		if VerifyPassword("Admin@2026", bad) {
			t.Fatalf("expected malformed hash %q to fail", bad)
		}
	}
}

func TestSignAndVerifyJWT_ValidTamperedExpiredAndMalformed(t *testing.T) {
	const secret = "test-slotmatrix-secret"
	tok, err := SignJWT(7, "admin@slotmatrix.dev", "Dr. Chau", RoleClinicAdmin, secret, time.Hour)
	if err != nil {
		t.Fatalf("SignJWT failed: %v", err)
	}

	claims, ok := VerifyJWT(tok, secret)
	if !ok || claims == nil {
		t.Fatal("expected valid JWT verification")
	}
	if claims.UserID != 7 || claims.Email != "admin@slotmatrix.dev" || claims.Role != RoleClinicAdmin {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Wrong secret
	if _, ok := VerifyJWT(tok, "wrong-secret"); ok {
		t.Fatal("expected wrong secret to fail")
	}

	// Tampered payload
	parts := strings.Split(tok, ".")
	if _, ok := VerifyJWT(parts[0]+"."+parts[1]+"x."+parts[2], secret); ok {
		t.Fatal("expected tampered JWT to fail")
	}

	// Expired token
	if _, ok := VerifyJWT(tok, secret, claims.Exp+10); ok {
		t.Fatal("expected expired token to fail")
	}

	// Default TTL when <= 0
	tokDefault, err := SignJWT(2, "desk@slotmatrix.dev", "Mai", RoleReceptionist, secret, 0)
	if err != nil {
		t.Fatalf("default TTL SignJWT failed: %v", err)
	}
	if _, ok := VerifyJWT(tokDefault, secret); !ok {
		t.Fatal("expected default-TTL token to verify")
	}

	// Malformed inputs
	for _, bad := range []string{"", "one.two", "a.b.!!!invalid!!!"} {
		if _, ok := VerifyJWT(bad, secret); ok {
			t.Fatalf("expected malformed token %q to fail", bad)
		}
	}
}

func TestRoleHasAtLeast_ThreeTierHierarchy(t *testing.T) {
	cases := []struct {
		actual   Role
		required Role
		want     bool
	}{
		{RoleClinicAdmin, RoleViewer, true},
		{RoleClinicAdmin, RoleReceptionist, true},
		{RoleClinicAdmin, RoleClinicAdmin, true},
		{RoleReceptionist, RoleViewer, true},
		{RoleReceptionist, RoleReceptionist, true},
		{RoleReceptionist, RoleClinicAdmin, false},
		{RoleViewer, RoleViewer, true},
		{RoleViewer, RoleReceptionist, false},
		{Role("UNKNOWN"), RoleViewer, false},
	}
	for _, tc := range cases {
		if got := RoleHasAtLeast(tc.actual, tc.required); got != tc.want {
			t.Fatalf("RoleHasAtLeast(%s, %s) = %v, want %v", tc.actual, tc.required, got, tc.want)
		}
	}
}
