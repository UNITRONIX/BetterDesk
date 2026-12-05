package auth

import (
	"strings"
	"unicode"
)

const profileFieldMaxRunes = 200

// ProfileName builds a panel first and last name from directory attributes.
// given and family win when they are non-empty. A missing half is taken from
// display, split on the last space ("Jane Mary Doe" → "Jane Mary" / "Doe").
// A single-word display name becomes the first name.
func ProfileName(given, family, display string) (first, last string) {
	given = cleanProfileField(given)
	family = cleanProfileField(family)
	splitFirst, splitLast := splitDisplayName(cleanProfileField(display))
	if given != "" {
		first = given
	} else {
		first = splitFirst
	}
	if family != "" {
		last = family
	} else {
		last = splitLast
	}
	return truncateProfileField(first), truncateProfileField(last)
}

// SanitizeProfileEmail keeps a directory email that can be stored on the user
// profile. Values without @, or with whitespace, are dropped. The caller
// still signs the user in.
func SanitizeProfileEmail(email string) string {
	email = truncateProfileField(cleanProfileField(email))
	if email == "" || strings.Contains(email, " ") || !strings.Contains(email, "@") {
		return ""
	}
	return email
}

func splitDisplayName(display string) (first, last string) {
	if display == "" {
		return "", ""
	}
	i := strings.LastIndex(display, " ")
	if i < 0 {
		return display, ""
	}
	return strings.TrimSpace(display[:i]), strings.TrimSpace(display[i+1:])
}

func cleanProfileField(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			if unicode.IsSpace(r) {
				b.WriteRune(' ')
			}
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func truncateProfileField(s string) string {
	runes := []rune(s)
	if len(runes) > profileFieldMaxRunes {
		return string(runes[:profileFieldMaxRunes])
	}
	return s
}
