package markdown

import (
	"net/http"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark/text"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_Parse(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Src   string
		Types []document.BlockNodeType
		Check func(t *testing.T, blocks []document.Block)
		Err   error
	}{
		"Unsupported Markdown": {
			Src: "# Title\n\n| a |\n| - |\n",
			Err: unsupported(3, "tables are not supported"),
		},
		"Markup the builder refuses": {
			Src: strings.Repeat("a\n\n", 501),
			Err: assert.AnError,
		},
		"Empty document": {
			Src:   "---\nstatus: open\n---\n",
			Types: []document.BlockNodeType{},
		},
		"Every supported block": {
			Src: "# Title\n\nSome **bold** text.\n\n> quoted\n\n- one\n- two\n\n1. first\n\n- [x] done\n\n---\n\n```go\nx := 1\n```\n\n```mermaid\ngraph TD; A-->B;\n```\n",
			Types: []document.BlockNodeType{
				document.BlockNodeHeading,
				document.BlockNodeParagraph,
				document.BlockNodeBlockquote,
				document.BlockNodeBulletList,
				document.BlockNodeOrderedList,
				document.BlockNodeTaskList,
				document.BlockNodeHorizontalRule,
				document.BlockNodeCodeBlock,
				document.BlockNodeMermaidBlock,
			},
			Check: func(t *testing.T, blocks []document.Block) {
				t.Helper()

				uid, ok := blocks[0].UID()
				assert.True(t, ok)
				assert.NotEmpty(t, uid)
				assert.Equal(t, 1, blocks[0].Attrs[document.AttrLevel])
				assert.Equal(t, "go", blocks[7].Attrs[document.AttrLanguage])
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			blocks, err := Parse(c.Src)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			types := make([]document.BlockNodeType, len(blocks))
			for i, b := range blocks {
				types[i] = b.Type
			}

			assert.Equal(t, c.Types, types)

			if c.Check != nil {
				c.Check(t, blocks)
			}
		})
	}
}

func Test_toMarkup(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Src    string
		Result string
		Err    error
	}{
		"Front matter is dropped": {
			Src:    "---\nparticipants: [architect]\nstatus: open\n---\n\n# Topic\n",
			Result: "<h1>Topic</h1>",
		},
		"Headings keep only their text": {
			Src:    "## The `a\\*b` and **bold** \\<part> &amp; more\n",
			Result: "<h2>The a\\*b and bold &lt;part> &amp; more</h2>",
		},
		"Heading holding what the blocks cannot hold": {
			Src: "## A <b>b</b>\n",
			Err: unsupported(1, "raw HTML is not supported"),
		},
		"Character references": {
			Src:    "&copy; &#65; &lt;\n",
			Result: "<p>© A &lt;</p>",
		},
		"Paragraph with every mark": {
			Src:    "A **b** *i* ~~s~~ `c<d` [link](https://x.test/?a=1&b=\"2\") <https://auto.test> & 1 < 2.\n",
			Result: `<p>A <b>b</b> <i>i</i> <s>s</s> <code>c&lt;d</code> <a href="https://x.test/?a=1&amp;b=&quot;2&quot;">link</a> <a href="https://auto.test">https://auto.test</a> &amp; 1 &lt; 2.</p>`,
		},
		"Nested marks": {
			Src:    "**bold *and italic***\n",
			Result: "<p><b>bold <i>and italic</i></b></p>",
		},
		"Soft line break becomes a space": {
			Src:    "one\ntwo\n",
			Result: "<p>one two</p>",
		},
		"Escaped Markdown stays literal": {
			Src:    "\\*not bold\\* and \\`not code\\`\n",
			Result: "<p>*not bold* and `not code`</p>",
		},
		"Quote holding blocks": {
			Src:    "> one\n>\n> - two\n",
			Result: "<blockquote><p>one</p><ul><li>two</li></ul></blockquote>",
		},
		"Nested lists": {
			Src:    "- one\n  - two\n    1. three\n- four\n",
			Result: "<ul><li>one<ul><li>two<ol><li>three</li></ol></li></ul></li><li>four</li></ul>",
		},
		"Loose list": {
			Src:    "- one\n\n  more\n\n- two\n",
			Result: "<ul><li>one<p>more</p></li><li>two</li></ul>",
		},
		"Entry starting with a code block": {
			Src:    "-     code\n",
			Result: "<ul><li><p></p><pre>code</pre></li></ul>",
		},
		"Empty entry": {
			Src:    "-\n",
			Result: "<ul><li></li></ul>",
		},
		"Numbered list keeps its start": {
			Src:    "3. three\n4. four\n",
			Result: `<ol start="3"><li>three</li><li>four</li></ol>`,
		},
		"Task list": {
			Src:    "- [x] done\n- [ ] open\n",
			Result: `<tasks><task checked="true">done</task><task>open</task></tasks>`,
		},
		"Rule": {
			Src:    "***\n",
			Result: "<hr/>",
		},
		"Fenced code keeps its text": {
			Src:    "```go\nif a < b && c {\n\treturn \"</pre>\" + \"&lt;/pre>\"\n}\n```\n",
			Result: "<pre language=\"go\">if a < b && c {\n\treturn \"&lt;/pre>\" + \"&amp;lt;/pre>\"\n}</pre>",
		},
		"Indented code": {
			Src:    "    plain\n",
			Result: "<pre>plain</pre>",
		},
		"Mermaid fence": {
			Src:    "```mermaid\ngraph TD; A-->B;\n```\n",
			Result: "<mermaid>graph TD; A-->B;</mermaid>",
		},
		"Deeper headings become bold paragraphs": {
			Src:    "# One\n\n#### Four **x**\n\n###### Six\n\n####\n",
			Result: "<h1>One</h1><p><b>Four x</b></p><p><b>Six</b></p><p></p>",
		},
		"Deep heading holding what the blocks cannot hold": {
			Src: "---\na: b\n---\n# One\n\n#### ![x](y)\n",
			Err: unsupported(6, "images are not supported"),
		},
		"Table": {
			Src: "text\n\n| a | b |\n| - | - |\n| 1 | 2 |\n",
			Err: unsupported(3, "tables are not supported"),
		},
		"HTML block": {
			Src: "<details>\nx\n</details>\n",
			Err: unsupported(1, "raw HTML is not supported"),
		},
		"Inline HTML": {
			Src: "one\n\na <b>b</b>\n",
			Err: unsupported(3, "raw HTML is not supported"),
		},
		"Image": {
			Src: "![alt](https://x.test/i.png)\n",
			Err: unsupported(1, "images are not supported"),
		},
		"Hard line break": {
			Src: "one  \ntwo\n",
			Err: unsupported(1, "hard line breaks are not supported"),
		},
		"Mixed task list": {
			Src: "- [ ] task\n- plain\n",
			Err: unsupported(2, "a list cannot mix tasks and plain entries"),
		},
		"Error in a nested block": {
			Src: "> - ![x](y)\n",
			Err: unsupported(1, "images are not supported"),
		},
		"Error in an entry's text": {
			Src: "- [ ] ![x](y)\n",
			Err: unsupported(1, "images are not supported"),
		},
		"Error in a mark": {
			Src: "**![x](y)**\n",
			Err: unsupported(1, "images are not supported"),
		},
		"Error in an entry's nested block": {
			Src: "- one\n\n  | a |\n  | - |\n",
			Err: unsupported(3, "tables are not supported"),
		},
		"Error in a later list entry": {
			Src: "1. one\n2. ![x](y)\n",
			Err: unsupported(2, "images are not supported"),
		},
		"Link reference definition": {
			Src:    "[a][r]\n\n[r]: https://x.test\n",
			Result: `<p><a href="https://x.test">a</a></p>`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := toMarkup(c.Src)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_isTask(t *testing.T) {
	t.Parallel()

	assert.False(t, isTask(nil))

	doc := _parser.Parse(text.NewReader([]byte("- [ ] task\n- plain\n-\n")))
	list := doc.FirstChild()
	require.NotNil(t, list)

	assert.True(t, isTask(list.FirstChild()))
	assert.False(t, isTask(list.FirstChild().NextSibling()))
	assert.False(t, isTask(list.LastChild()))
}

// unsupported builds the error Parse returns for Markdown the blocks
// cannot hold.
func unsupported(line int, reason string) error {
	return errutil.New(http.StatusUnprocessableEntity, "markdown.unsupported", "line %d: %s", line, reason)
}
