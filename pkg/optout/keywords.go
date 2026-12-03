// Package optout classifies inbound messages that opt a sender out of, or back into,
// a messaging channel platform-wide.
package optout

import (
	"strings"
	"unicode"
)

// Action is what an inbound message asks for.
type Action int

const (
	// None is an ordinary message.
	None Action = iota
	// OptOut stops all messages from the platform to the sender on the channel.
	OptOut
	// OptIn removes an earlier opt-out.
	OptIn
)

func (a Action) String() string {
	switch a {
	case OptOut:
		return "opt_out"
	case OptIn:
		return "opt_in"
	default:
		return "none"
	}
}

// OptOutKeywords stop messages when they are the whole message (English and Swahili).
// Words that also occur naturally in a conversation (cancel, end, quit) are not listed:
// they must not unsubscribe someone from the whole platform.
var OptOutKeywords = []string{"STOP", "STOP ALL", "UNSUBSCRIBE", "OPT OUT", "OPTOUT", "ACHA", "SITISHA", "KOMESHA"}

// OptInKeywords resume messages after an opt-out.
var OptInKeywords = []string{"START", "UNSTOP", "RESUME", "ENDELEA", "REJEA"}

var keywords = func() map[string]Action {
	m := make(map[string]Action, len(OptOutKeywords)+len(OptInKeywords))
	for _, k := range OptOutKeywords {
		m[k] = OptOut
	}
	for _, k := range OptInKeywords {
		m[k] = OptIn
	}
	return m
}()

// maxKeywordLength bounds the text inspected; longer messages are never keywords.
const maxKeywordLength = 64

// Classify reports whether text, as a whole, is an opt-out or opt-in keyword. Case,
// surrounding whitespace and punctuation, repeated inner spaces and inner hyphens or
// underscores are ignored ("Stop!", " opt-out ", "Stop  all").
func Classify(text string) Action {
	if len(text) > maxKeywordLength {
		return None
	}
	return keywords[Normalise(text)]
}

// Normalise is the form Classify compares against the keyword lists.
func Normalise(text string) string {
	trimmed := strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	trimmed = strings.Map(func(r rune) rune {
		if r == '-' || r == '_' {
			return ' '
		}
		return r
	}, trimmed)
	return strings.ToUpper(strings.Join(strings.Fields(trimmed), " "))
}
