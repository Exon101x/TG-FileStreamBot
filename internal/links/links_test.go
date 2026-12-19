package links

import (
	"testing"
	"time"
)

func TestLinkStatus(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	before := now.Add(-time.Second)
	after := now.Add(time.Second)
	revokedAt := before

	cases := []struct {
		name string
		link *Link
		want Status
	}{
		{name: "active", link: &Link{ExpiresAt: &after, MaxDownloads: 2, DownloadCount: 1}, want: StatusActive},
		{name: "unlimited", link: &Link{}, want: StatusActive},
		{name: "expired", link: &Link{ExpiresAt: &before}, want: StatusExpired},
		{name: "expires now", link: &Link{ExpiresAt: &now}, want: StatusExpired},
		{name: "exhausted", link: &Link{MaxDownloads: 2, DownloadCount: 2}, want: StatusExhausted},
		{name: "over download limit", link: &Link{MaxDownloads: 2, DownloadCount: 3}, want: StatusExhausted},
		{name: "revoked", link: &Link{RevokedAt: &revokedAt}, want: StatusRevoked},
		{name: "revoked takes priority", link: &Link{RevokedAt: &revokedAt, ExpiresAt: &before, MaxDownloads: 1, DownloadCount: 1}, want: StatusRevoked},
		{name: "nil link", link: nil, want: StatusRevoked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.link.Status(now); got != tc.want {
				t.Fatalf("Status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLinkStateHelpers(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Minute)
	link := &Link{ExpiresAt: &expiry, MaxDownloads: 3, DownloadCount: 2}
	if link.IsRevoked() {
		t.Fatal("link must not be revoked")
	}
	if link.IsExpired(now) {
		t.Fatal("link must not be expired before expiry")
	}
	if link.IsExhausted() {
		t.Fatal("link must not be exhausted below the limit")
	}
	revokedAt := now
	link.RevokedAt = &revokedAt
	if !link.IsRevoked() {
		t.Fatal("link must be revoked")
	}
}
