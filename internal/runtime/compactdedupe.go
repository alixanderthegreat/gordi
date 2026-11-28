package runtime

import (
	"regexp"
	"strings"
	"unicode"
)

// The summary a compaction leaves is read in front of every later request, so whatever it repeats,
// the model reads twice, and whatever secret it keeps is sent every time. These keep the facts and
// sections free of both (#28).

var (
	// credentialWord names a secret; with an opaque value near it, the value is the secret.
	credentialWord = regexp.MustCompile(`(?i)\b(token|password|passwd|passphrase|secret|api[ _-]?key|private[ _-]key|authorization|bearer|credential)s?\b`)
	// credentialValue is a credential word and the opaque value that follows it on the same line.
	credentialValue = regexp.MustCompile(`(?i)\b((?:token|password|passwd|passphrase|secret|api[ _-]?key|private[ _-]key|authorization|bearer|credential)s?\b[^\n]{0,24}?)([A-Za-z0-9+/=_-]{16,})`)
	// tokenShape is a key whose prefix gives it away, wherever it appears.
	tokenShape = regexp.MustCompile(`\b(?:sk-|ghp_|gho_|ghs_|github_pat_|glpat-|xox[abp]-|AKIA)[A-Za-z0-9_-]{8,}`)
	opaque     = regexp.MustCompile(`[A-Za-z0-9+/=_-]{16,}`)
	// summaryWord is a word as the retold-paragraph check counts it: paths and ids stay whole.
	summaryWord = regexp.MustCompile(`[a-z0-9_./-]{3,}`)
)

// isOpaque reports whether s looks like a key rather than a word or a path: letters and digits mixed.
func isOpaque(s string) bool {
	letter, digit := false, false
	for _, r := range s {
		letter = letter || unicode.IsLetter(r)
		digit = digit || unicode.IsDigit(r)
	}
	return letter && digit
}

// isCredentialFact reports whether a fact carries a secret: a known key shape, or a credential word
// with an opaque value. A commit hash or another id alone is not one.
func isCredentialFact(fact string) bool {
	if tokenShape.MatchString(fact) {
		return true
	}
	if !credentialWord.MatchString(fact) {
		return false
	}
	for _, v := range opaque.FindAllString(fact, -1) {
		if isOpaque(v) {
			return true
		}
	}
	return false
}

// maskCredentials replaces the secrets in text with [masked], leaving the words around them. The
// earlier sections are masked again at every compaction, so the placeholder must not itself read as
// a credential word: "[secret]" did, and masked the commit hash after it on the next pass.
func maskCredentials(text string) string {
	text = credentialValue.ReplaceAllStringFunc(text, func(m string) string {
		sub := credentialValue.FindStringSubmatch(m)
		if !isOpaque(sub[2]) {
			return m
		}
		return sub[1] + "[masked]"
	})
	return tokenShape.ReplaceAllString(text, "[masked]")
}

// factAnchors returns the exact details in a fact: links, addresses, paths (strong) and ids with a
// digit (weak), as they would be compared.
func factAnchors(fact string) (strong, weak []string) {
	for _, tok := range strings.Fields(fact) {
		tok = strings.Trim(tok, "()[]{}<>\"'`,;:.!?*")
		tok = strings.TrimRight(tok, "/")
		switch {
		case len(tok) >= 4 && (strings.Contains(tok, "/") || strings.Contains(tok, "@")):
			strong = append(strong, tok)
		case len(tok) >= 3 && strings.IndexFunc(tok, unicode.IsDigit) >= 0:
			weak = append(weak, tok)
		}
	}
	return strong, weak
}

// factText is a fact's words, lowercased and padded, so containment matches whole words only.
func factText(fact string) string {
	f := strings.FieldsFunc(strings.ToLower(fact), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return " " + strings.Join(f, " ") + " "
}

// addFacts appends to facts each new one that adds something: not a credential, not already there
// in other words. A fact whose links, addresses and paths are all kept already is a rewording; so
// is one whose words sit inside a kept fact. A kept fact whose words sit inside a new one gives
// way to it, in its place. Credentials already kept are dropped.
func addFacts(facts, more []string) []string {
	kept := make([]string, 0, len(facts)+len(more))
	for _, f := range facts {
		if !isCredentialFact(f) {
			kept = append(kept, f)
		}
	}
	anchors := map[string]bool{}
	note := func(f string) {
		strong, weak := factAnchors(f)
		for _, a := range append(strong, weak...) {
			anchors[a] = true
		}
	}
	for _, f := range kept {
		note(f)
	}

next:
	for _, f := range more {
		if f == "" || isCredentialFact(f) {
			continue
		}
		if strong, weak := factAnchors(f); len(strong) > 0 {
			all := true
			for _, a := range append(strong, weak...) {
				all = all && anchors[a]
			}
			if all {
				continue
			}
		}
		text := factText(f)
		for i, k := range kept {
			kt := factText(k)
			if strings.Contains(kt, text) {
				continue next
			}
			if strings.Contains(text, kt) {
				kept[i] = f
				note(f)
				continue next
			}
		}
		kept = append(kept, f)
		note(f)
	}
	return kept
}

// Limits for withoutRetold: a paragraph this long, this much made of words already in the earlier
// sections, is a retelling. Shorter ones are kept: a line of a list says little in few words.
const (
	retoldMinWords = 12
	retoldShare    = 0.8
)

// withoutRetold drops from a new section each paragraph that retells the earlier sections. The model
// is asked not to repeat the summary in front of it and doesn't always manage: one section began by
// retelling the two before it, nearly word for word.
func withoutRetold(section string, earlier []string) string {
	if len(earlier) == 0 {
		return section
	}
	seen := map[string]bool{}
	for _, s := range earlier {
		for _, w := range summaryWord.FindAllString(strings.ToLower(s), -1) {
			seen[w] = true
		}
	}
	var out []string
	for _, para := range strings.Split(section, "\n") {
		words := map[string]bool{}
		for _, w := range summaryWord.FindAllString(strings.ToLower(para), -1) {
			words[w] = true
		}
		old := 0
		for w := range words {
			if seen[w] {
				old++
			}
		}
		if len(words) >= retoldMinWords && float64(old) >= retoldShare*float64(len(words)) {
			continue
		}
		out = append(out, para)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
