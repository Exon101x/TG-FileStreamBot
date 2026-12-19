package access

import (
	"errors"
	"strings"
	"testing"
)

func TestParseRole(t *testing.T) {
	cases := []struct {
		input string
		want  Role
	}{
		{"user", RoleUser},
		{" ADMIN ", RoleAdmin},
		{"Owner", RoleOwner},
	}
	for _, tc := range cases {
		got, err := ParseRole(tc.input)
		if err != nil {
			t.Fatalf("ParseRole(%q): %v", tc.input, err)
		}
		if got != tc.want {
			t.Fatalf("ParseRole(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	if _, err := ParseRole("root"); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("invalid role error = %v, want ErrInvalidRole", err)
	}
}

func TestRolePermissions(t *testing.T) {
	cases := []struct {
		name        string
		role        Role
		admin       bool
		viewAdmin   bool
		manageLinks bool
		manageUsers bool
		broadcast   bool
	}{
		{name: "user", role: RoleUser},
		{name: "admin", role: RoleAdmin, admin: true, viewAdmin: true, manageLinks: true},
		{name: "owner", role: RoleOwner, admin: true, viewAdmin: true, manageLinks: true, manageUsers: true, broadcast: true},
		{name: "unknown", role: Role("unknown")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.role.IsAdmin(); got != tc.admin {
				t.Fatalf("IsAdmin = %v, want %v", got, tc.admin)
			}
			if got := tc.role.CanViewAdmin(); got != tc.viewAdmin {
				t.Fatalf("CanViewAdmin = %v, want %v", got, tc.viewAdmin)
			}
			if got := tc.role.CanManageLinks(); got != tc.manageLinks {
				t.Fatalf("CanManageLinks = %v, want %v", got, tc.manageLinks)
			}
			if got := tc.role.CanManageUsers(); got != tc.manageUsers {
				t.Fatalf("CanManageUsers = %v, want %v", got, tc.manageUsers)
			}
			if got := tc.role.CanBroadcast(); got != tc.broadcast {
				t.Fatalf("CanBroadcast = %v, want %v", got, tc.broadcast)
			}
		})
	}
}

func TestCheckQuota(t *testing.T) {
	if err := CheckQuota(Limits{}, Usage{LinksCreated: 1000, BytesServed: 1 << 40}, 1, 1); err != nil {
		t.Fatalf("zero limits must be unlimited: %v", err)
	}
	if err := CheckQuota(Limits{DailyLinks: 2, DailyBytes: 100}, Usage{LinksCreated: 1, BytesServed: 50}, 1, 50); err != nil {
		t.Fatalf("usage within limits must pass: %v", err)
	}
	if err := CheckQuota(Limits{DailyLinks: 2}, Usage{LinksCreated: 2}, 1, 0); !errors.Is(err, ErrQuotaExceeded) || !strings.Contains(err.Error(), "daily link limit") {
		t.Fatalf("link quota error = %v, want daily link limit", err)
	}
	if err := CheckQuota(Limits{DailyBytes: 100}, Usage{BytesServed: 60}, 0, 41); !errors.Is(err, ErrQuotaExceeded) || !strings.Contains(err.Error(), "daily byte limit") {
		t.Fatalf("byte quota error = %v, want daily byte limit", err)
	}
	if err := CheckQuota(Limits{}, Usage{}, -1, 0); !errors.Is(err, ErrInvalidUsage) {
		t.Fatalf("negative usage error = %v, want ErrInvalidUsage", err)
	}
	if err := CheckQuota(Limits{}, Usage{}, 0, -1); !errors.Is(err, ErrInvalidUsage) {
		t.Fatalf("negative bytes error = %v, want ErrInvalidUsage", err)
	}
}
