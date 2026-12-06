package recall

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The gate and the query former (greatproject #1623, phase 1). Almost half of what a person sends
// is a few words - "merged", "🤝", "go ahead, start step 2" - and searching for those words finds
// noise and still fills a card. A message with nothing to look up gets no card; a short one is
// searched together with the end of the reply it answers, which is where its meaning is.

// shortWords is how many content words make a message mean something by itself. Below it, the
// reply before the message goes into the query too.
const shortWords = 4

// goAhead are the words of agreeing to what the reply before offered ("yes, please", "let's do
// it", "advance"): with nothing else, the reply is what the message is about. An acknowledgement
// ("merged", "ok", "🤝") has none of them and gets no card.
var goAhead = map[string]bool{}

func init() {
	for _, w := range strings.Fields("yes yeah ya yep yup please go ahead do let let's lets start advance continue proceed keep carry") {
		goAhead[w] = true
	}
}

// prevChars is how much of the end of the reply before goes into a short message's query: the
// end is where a reply says what it did and what it offers next.
const prevChars = 400

// stopWords carry no subject of their own: function words, and the words of a go-ahead, an
// acknowledgement or a greeting.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`
		a an the and or but so if then than that this these those it its it's is are was were be been
		being am do does did done doing have has had having to of in on at by for with from as into
		about up down out off over again just also too very really now here there what which who whom
		whose when where why how all any both each few more most some such no nor not only own same can
		will would should could shall may might must i i'm i've i'd i'll me my we we're we've we'll us
		our you you're you've your he she they them their let let's lets get got go going gone ahead
		yes yeah ya yep yup ok okay sure fine right well alright cool nice neat great good awesome
		thanks thank thx please pls merged merge approved done finished rebooted continue keep advance
		proceed start started starting carry on along feel free inclined welcome bad wait hmm huh oh ah
		lol wow whoa hey hi hello morning evening night guess gordi gordy gordie grodi claude buddy
		dude man pal friend both either`) {
		stopWords[w] = true
	}
}

// ContentWords are the words of text that carry a subject: see contentWords.
func ContentWords(text string) []string { return contentWords(text) }

// contentWords are the words of text that carry a subject: letters and digits (with a # or a
// path's punctuation inside), lowercased, without the stop words. Emoji and punctuation alone
// carry none.
func contentWords(text string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("#'_./-", r))
	}) {
		f = strings.Trim(f, "'./-")
		if f == "" || stopWords[f] || !strings.ContainsFunc(f, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// Query is what to search the library for when message is sent after the reply prev, or false
// when the message has nothing to look up. A message with few content words is searched with the
// end of prev in front of it; one with none is searched as the end of prev when it agrees to it,
// and not at all otherwise.
func Query(message, prev string) (string, bool) {
	message = strings.TrimSpace(message)
	prev = strings.TrimSpace(prev)
	n := len(contentWords(message))
	if n == 0 {
		if prev == "" || !agrees(message) {
			return "", false
		}
		return tail(prev, prevChars), true
	}
	if n >= shortWords || prev == "" {
		return message, true
	}
	return tail(prev, prevChars) + "\n\n" + message, true
}

// agrees reports whether text holds a go-ahead word.
func agrees(text string) bool {
	for _, f := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(unicode.IsLetter(r) || r == '\'')
	}) {
		if goAhead[f] {
			return true
		}
	}
	return false
}

// tail is the last n bytes of s, starting at a word, and never splitting a character.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for !utf8.ValidString(s) {
		s = s[1:]
	}
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 && i < len(s)/2 {
		s = s[i+1:]
	}
	return s
}
