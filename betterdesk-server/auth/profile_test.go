package auth

import (
	"strings"
	"testing"
)

func TestProfileName(t *testing.T) {
	tests := []struct {
		name          string
		given, family string
		display       string
		wantFirst     string
		wantLast      string
	}{
		{name: "given and family win", given: "Jane", family: "Roe", display: "J. Doe", wantFirst: "Jane", wantLast: "Roe"},
		{name: "split display on last space", display: "Jane Mary Doe", wantFirst: "Jane Mary", wantLast: "Doe"},
		{name: "single word", display: "Jane", wantFirst: "Jane"},
		{name: "given only keeps last from display", given: "Jane", display: "Janet Doe", wantFirst: "Jane", wantLast: "Doe"},
		{name: "family only keeps first from display", family: "Doe", display: "Jane Doe", wantFirst: "Jane", wantLast: "Doe"},
		{name: "collapse whitespace", display: "  Jane \t  Doe  ", wantFirst: "Jane", wantLast: "Doe"},
		{name: "strip controls", display: "Ja\nne Doe", wantFirst: "Ja ne", wantLast: "Doe"},
		{name: "empty", display: "   "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, last := ProfileName(tt.given, tt.family, tt.display)
			if first != tt.wantFirst || last != tt.wantLast {
				t.Fatalf("ProfileName(%q, %q, %q) = %q %q, want %q %q", tt.given, tt.family, tt.display, first, last, tt.wantFirst, tt.wantLast)
			}
		})
	}
}

func TestProfileNameTruncates(t *testing.T) {
	display := strings.Repeat("A", 250) + " " + strings.Repeat("B", 10)
	first, last := ProfileName("", "", display)
	if len([]rune(first)) != profileFieldMaxRunes {
		t.Fatalf("first len = %d, want %d", len([]rune(first)), profileFieldMaxRunes)
	}
	if last != strings.Repeat("B", 10) {
		t.Fatalf("last = %q, want the surname kept after the given name is capped", last)
	}
}

func TestSanitizeProfileEmail(t *testing.T) {
	if got := SanitizeProfileEmail("  jane@example.com  "); got != "jane@example.com" {
		t.Fatalf("got %q", got)
	}
	if got := SanitizeProfileEmail("not-an-email"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := SanitizeProfileEmail("jane doe@example.com"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	long := strings.Repeat("a", 180) + "@" + strings.Repeat("b", 40) + ".com"
	got := SanitizeProfileEmail(long)
	if len([]rune(got)) != profileFieldMaxRunes {
		t.Fatalf("len = %d, want %d", len([]rune(got)), profileFieldMaxRunes)
	}
}
