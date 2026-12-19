package utils

import "testing"

func TestTimeFormatZero(t *testing.T) {
	if got := TimeFormat(0); got != "0 seconds" {
		t.Fatalf("TimeFormat(0) = %q, want %q", got, "0 seconds")
	}
	if got := TimeFormat(3661); got != "1 hour, 1 minute, 1 second" {
		t.Fatalf("TimeFormat(3661) = %q", got)
	}
}
