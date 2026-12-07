// Package devlinks links pull requests, branches and commits on GitHub to
// the Meadowboard items they name, such as "MDW-12" in a branch name or a
// pull request title.
package devlinks

import (
	"regexp"
	"slices"
	"strings"
)

// An item reference is a project key (2–10 upper-case letters or digits,
// starting with a letter) and a number. Lower-case keys are accepted too,
// since branch names are often lower case; the server matches keys
// case-insensitively.
var (
	refPattern     = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])([a-z][a-z0-9]{1,9})-([1-9][0-9]{0,9})(?:[^A-Za-z0-9]|$)`)
	closingPattern = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s*:?\s+((?:[a-z][a-z0-9]{1,9}-[1-9][0-9]{0,9}(?:\s*,\s*|\s+and\s+)?)+)`)
)

// Refs returns the item references in text, upper-cased, without
// duplicates, in the order they first appear.
func Refs(text string) []string {
	var out []string
	// Matches can share the separator between them, so scan from each
	// match's end minus one.
	for i := 0; i < len(text); {
		m := refPattern.FindStringSubmatchIndex(text[i:])
		if m == nil {
			break
		}
		ref := strings.ToUpper(text[i+m[2]:i+m[3]] + "-" + text[i+m[4]:i+m[5]])
		if !slices.Contains(out, ref) {
			out = append(out, ref)
		}
		i += m[5]
	}
	return out
}

// ClosingRefs returns the references that text says it closes, as in
// "Fixes MDW-12" or "closes MDW-3, MDW-4".
func ClosingRefs(text string) []string {
	var out []string
	for _, m := range closingPattern.FindAllStringSubmatch(text, -1) {
		for _, ref := range Refs(m[1]) {
			if !slices.Contains(out, ref) {
				out = append(out, ref)
			}
		}
	}
	return out
}
