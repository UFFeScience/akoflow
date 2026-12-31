package workflow

import (
	"strings"
	"unicode"
)

// Identifier canonicalizes authored workflow and activity names for persistence.
func Identifier(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' {
			return r
		}
		return '-'
	}, value), "-")
}
