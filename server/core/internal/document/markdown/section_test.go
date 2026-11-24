package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Section(t *testing.T) {
	t.Parallel()

	blocks, err := Parse("# Doc\n\n## Messages\n\n### a · 1\n\nfirst\n\n### b · 2\n\nsecond\n\n#### View\n\n- list\n\n## Outcome\n\ndone\n\n### a · 1\n\nlater copy\n")
	require.NoError(t, err)

	cc := map[string]struct {
		Heading string
		Result  string
		Found   bool
	}{
		"No heading matches": {
			Heading: "Missing",
		},
		"Text that is not a heading": {
			Heading: "first",
		},
		"Markdown markers are not part of the text": {
			Heading: " ### b · 2 ",
		},
		"Section of a deeper heading stops at a higher one": {
			Heading: "b · 2",
			Result:  "### b · 2\n\nsecond\n\n**View**\n\n- list\n",
			Found:   true,
		},
		"First match wins": {
			Heading: "a · 1",
			Result:  "### a · 1\n\nfirst\n",
			Found:   true,
		},
		"Section holding deeper headings": {
			Heading: "Messages",
			Result:  "## Messages\n\n### a · 1\n\nfirst\n\n### b · 2\n\nsecond\n\n**View**\n\n- list\n",
			Found:   true,
		},
		"Last section runs to the end": {
			Heading: "Outcome",
			Result:  "## Outcome\n\ndone\n\n### a · 1\n\nlater copy\n",
			Found:   true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, found := Section(blocks, c.Heading)

			assert.Equal(t, c.Found, found)
			assert.Equal(t, c.Result, Render(res))
		})
	}
}
