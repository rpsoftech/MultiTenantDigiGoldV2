package kyc

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NameMatches says whether the name on a customer's profile is the name of a PAN holder.
//
// Case, punctuation, extra spaces and the order of the words do not count. An initial (a word of one letter), on either
// side, matches a word that starts with it. Every word of the customer's name must match a different word of the
// holder's name, and at least two must, unless the holder's name has only one word. The two names must also share at
// least one whole word: initials alone name nobody, and the PAN itself gives away the first letter of the surname.
// Anything else is a mismatch.
func NameMatches(customer, holder string) bool {
	c, h := nameWords(customer), nameWords(holder)
	if len(c) == 0 || len(h) == 0 || (len(c) < 2 && len(h) > 1) {
		return false
	}
	if !slices.ContainsFunc(c, func(w string) bool { return !isInitial(w) && slices.Contains(h, w) }) {
		return false
	}
	// Give every word of the customer its own word of the holder. A word already taken is handed over when its owner
	// can move to another one, so the order in which the words are tried makes no difference.
	owner := make([]int, len(h)) // 1 based index into c, 0 is free
	var place func(i int, tried []bool) bool
	place = func(i int, tried []bool) bool {
		for j := range h {
			if tried[j] || !wordMatches(c[i], h[j]) {
				continue
			}
			tried[j] = true
			if owner[j] == 0 || place(owner[j]-1, tried) {
				owner[j] = i + 1
				return true
			}
		}
		return false
	}
	for i := range c {
		if !place(i, make([]bool, len(h))) {
			return false
		}
	}
	return true
}

// apostrophes are dropped, not split on, so D'Souza is the word dsouza.
var apostrophes = strings.NewReplacer("'", "", "’", "", "‘", "", "ʼ", "", "`", "", "´", "")

// nameWords is the lower case words of a name. Everything that is not a letter, a mark or a digit separates them.
func nameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(apostrophes.Replace(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r)
	})
}

func isInitial(w string) bool { return utf8.RuneCountInString(w) == 1 }

func wordMatches(a, b string) bool {
	return a == b || (isInitial(a) && strings.HasPrefix(b, a)) || (isInitial(b) && strings.HasPrefix(a, b))
}
