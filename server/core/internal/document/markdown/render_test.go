package markdown

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Render(t *testing.T) {
	t.Parallel()

	text := func(s string, marks ...document.Mark) document.Block {
		return document.Block{Type: document.BlockNodeText, Text: s, Marks: marks}
	}

	para := func(content ...document.Block) document.Block {
		return document.Block{Type: document.BlockNodeParagraph, Content: content}
	}

	bold := document.Mark{Type: _markBold}
	italic := document.Mark{Type: _markItalic}
	code := document.Mark{Type: _markCode}
	underline := document.Mark{Type: "underline"}
	link := func(href string) document.Mark {
		return document.Mark{Type: _markLink, Attrs: document.Attributes{"href": href}}
	}

	cc := map[string]struct {
		Blocks []document.Block
		Result string
	}{
		"No blocks": {
			Result: "",
		},
		"Marks shared across text nodes": {
			Blocks: []document.Block{para(
				text("bold ", bold),
				text("and italic", bold, italic),
				text(" plain"),
			)},
			Result: "**bold *and italic*** plain\n",
		},
		"Space stays outside a mark": {
			Blocks: []document.Block{para(text("a"), text(" b ", bold), text("c"))},
			Result: "a **b** c\n",
		},
		"Underline has no Markdown form": {
			Blocks: []document.Block{para(text("under", underline))},
			Result: "under\n",
		},
		"Code spans pick a longer fence": {
			Blocks: []document.Block{para(text("a`b", code), text(" "), text("`x`", code))},
			Result: "``a`b`` `` `x` ``\n",
		},
		"Link with a target that needs brackets": {
			Blocks: []document.Block{para(text("here", link("https://x.test/a b(c)")))},
			Result: "[here](<https://x.test/a b(c)>)\n",
		},
		"Text that would start a block": {
			Blocks: []document.Block{para(text("1. not a list"))},
			Result: "1\\. not a list\n",
		},
		"Heading level is kept in range": {
			Blocks: []document.Block{{
				Type:    document.BlockNodeHeading,
				Attrs:   document.Attributes{document.AttrLevel: float64(5)},
				Content: []document.Block{text("Deep", bold)},
			}},
			Result: "### Deep\n",
		},
		"Titled code block keeps its code": {
			Blocks: []document.Block{{
				Type: document.BlockNodeTitledCodeBlock,
				Content: []document.Block{
					{Type: document.BlockNodeCodeBlockTitle, Content: []document.Block{text("main.go")}},
					{Type: document.BlockNodeCodeBlock, Attrs: document.Attributes{document.AttrLanguage: "go"}, Content: []document.Block{text("x := 1")}},
				},
			}},
			Result: "```go\nx := 1\n```\n",
		},
		"Entry without text holding a block": {
			Blocks: []document.Block{{
				Type: document.BlockNodeBulletList,
				Content: []document.Block{{
					Type: document.BlockNodeListItem,
					Content: []document.Block{
						para(),
						{Type: document.BlockNodeCodeBlock, Content: []document.Block{text("code")}},
					},
				}},
			}},
			Result: "-\n  ```\n  code\n  ```\n",
		},
		"Block without a Markdown form": {
			Blocks: []document.Block{
				{Type: document.BlockNodeMetricBlock},
				{Type: document.BlockNodeCalloutBlock, Content: []document.Block{para(text("x"))}},
			},
			Result: "<!-- oxynote:metricBlock -->\n\n<!-- oxynote:calloutBlock -->\n",
		},
		"Empty text nodes are skipped": {
			Blocks: []document.Block{para(text(""), text("x"), document.Block{Type: "hardBreak"})},
			Result: "x\n",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, Render(c.Blocks))
		})
	}

	// a whole Discussion renders as its golden file, and that file parses
	// back into the same blocks. UPDATE_GOLDEN=1 rewrites the golden file.
	t.Run("Round trip of a Discussion", func(t *testing.T) {
		t.Parallel()

		src, err := os.ReadFile(filepath.Join("testdata", "discussion.md"))
		require.NoError(t, err)

		blocks, err := Parse(string(src))
		require.NoError(t, err)

		rendered := Render(blocks)
		goldenPath := filepath.Join("testdata", "discussion.golden.md")

		if os.Getenv("UPDATE_GOLDEN") != "" {
			require.NoError(t, os.WriteFile(goldenPath, []byte(rendered), 0o600)) //nolint:gosec // a fixed path in testdata
		}

		golden, err := os.ReadFile(goldenPath) //nolint:gosec // a fixed path in testdata
		require.NoError(t, err)
		assert.Equal(t, string(golden), rendered)

		again, err := Parse(rendered)
		require.NoError(t, err)
		assert.Equal(t, rendered, Render(again))
	})
}
