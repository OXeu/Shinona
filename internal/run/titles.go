package run

import (
	"strings"
	"unicode/utf8"
)

// MaxTitleRunes bounds user-supplied conversation titles and project names.
const MaxTitleRunes = 80

func collapseTitleWhitespace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func normalizedTitle(text string) (string, bool) {
	text = collapseTitleWhitespace(text)
	return text, text != "" && utf8.RuneCountInString(text) <= MaxTitleRunes
}
