package optout

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClassify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		text string
		want Action
	}{
		{"STOP", OptOut},
		{"stop", OptOut},
		{"  Stop!  ", OptOut},
		{"stop all", OptOut},
		{"Stop   ALL.", OptOut},
		{"unsubscribe", OptOut},
		{"opt out", OptOut},
		{"opt-out", OptOut},
		{"OPTOUT", OptOut},
		{"acha", OptOut},
		{"Sitisha", OptOut},
		{"KOMESHA!!", OptOut},
		{"🛑 stop", OptOut},
		{"start", OptIn},
		{"UNSTOP", OptIn},
		{"Resume.", OptIn},
		{"endelea", OptIn},
		{"rejea", OptIn},
		{"cancel", None},
		{"end", None},
		{"quit", None},
		{"please stop", None},
		{"stop sending me jobs", None},
		{"stopp", None},
		{"", None},
		{"   ", None},
		{"menu", None},
		{strings.Repeat("stop ", 20), None},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, Classify(tt.text), "Classify(%q)", tt.text)
		})
	}
}

func TestKeywordListsAreNormalisedAndDisjoint(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, k := range append(append([]string{}, OptOutKeywords...), OptInKeywords...) {
		require.Equal(t, k, Normalise(k), "keyword %q must be in normal form", k)
		require.False(t, seen[k], "keyword %q listed twice", k)
		seen[k] = true
	}
}
