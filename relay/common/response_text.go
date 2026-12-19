package common

import "unicode"

// HasAnswerText checks a text delta without rewriting it. Whitespace, control
// characters, zero-width formatting and variation selectors alone cannot prove
// delivery. They must still be preserved inside real text, including emoji.
func HasAnswerText(text string) bool {
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) {
			continue
		}
		return true
	}
	return false
}
