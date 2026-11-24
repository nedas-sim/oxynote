// Package markdown converts between Markdown and the editor's blocks.
//
// Only the Markdown the editor's blocks can hold is accepted: headings,
// paragraphs, quotes, lists and task lists, rules, fenced code and
// Mermaid, and the inline marks bold, italic, strike, code and link.
// Anything else is refused with its line, never changed into something
// close to it. The one exception is a heading deeper than the editor
// offers, which becomes a bold paragraph.
package markdown

import (
	"bytes"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/assistant/markup"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// _maxHeadingLevel is the deepest heading the editor offers.
const _maxHeadingLevel = 3

// _langMermaid is the fence language that makes a Mermaid block.
const _langMermaid = "mermaid"

// _strongLevel is the emphasis level of bold text (**b**).
const _strongLevel = 2

// _parser parses Markdown with the GitHub extensions the blocks can hold.
// Tables are parsed only so that they can be refused.
var _parser = goldmark.New(goldmark.WithExtensions(
	extension.Strikethrough,
	extension.TaskList,
	extension.Table,
)).Parser()

// _frontmatter matches a YAML front matter block at the start of a file.
var _frontmatter = regexp.MustCompile(`\A---\r?\n(?s:.*?)\r?\n---[ \t]*(?:\r?\n|\z)`)

// _rawClose matches the start of a closing tag in the text of a raw
// element, which markup reads as the element's end.
var _rawClose = map[string]*regexp.Regexp{
	"pre":     regexp.MustCompile(`(?i)</(pre)`),
	"mermaid": regexp.MustCompile(`(?i)</(mermaid)`),
}

// _rawEscapedClose matches an escaped closing tag in the text of a raw
// element. markup unescapes one level of it, so the text gains a level.
var _rawEscapedClose = map[string]*regexp.Regexp{
	"pre":     regexp.MustCompile(`(?i)&((?:amp;)*)lt;/(pre)`),
	"mermaid": regexp.MustCompile(`(?i)&((?:amp;)*)lt;/(mermaid)`),
}

// _attrEscaper escapes text for an attribute value.
var _attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;")

// _textEscaper escapes text for element content.
var _textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;")

// Parse turns Markdown into the blocks it describes, each with a new
// uid. Front matter is dropped. Markdown the blocks cannot hold fails
// with a 422 that names its line.
func Parse(src string) ([]document.Block, error) {
	xml, err := toMarkup(src)
	if err != nil {
		return nil, err
	}

	if xml == "" {
		return []document.Block{}, nil
	}

	blocks, err := markup.Build(xml, document.RootBlock{})
	if err != nil {
		return nil, errutil.New(http.StatusUnprocessableEntity, "markdown.invalid", "%s", err.Error())
	}

	return blocks, nil
}

// toMarkup turns Markdown into the markup XML that markup.Build reads.
func toMarkup(src string) (string, error) {
	body := []byte(src)

	// the front matter is cut out, but the lines it held still count, so
	// an error names the line of the file the caller sent.
	skipped := 0

	if loc := _frontmatter.FindIndex(body); loc != nil {
		skipped = bytes.Count(body[:loc[1]], []byte("\n"))
		body = body[loc[1]:]
	}

	c := converter{src: body, skipped: skipped}

	if err := c.children(_parser.Parse(text.NewReader(body))); err != nil {
		return "", err
	}

	return c.out.String(), nil
}

// converter writes the markup for a parsed Markdown document.
type converter struct {
	// src is the Markdown the nodes point into.
	src []byte

	// skipped is the number of lines cut off the front of src.
	skipped int

	// out holds the markup written so far.
	out strings.Builder
}

// children writes every child block of n.
func (c *converter) children(n ast.Node) error {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if err := c.block(child); err != nil {
			return err
		}
	}

	return nil
}

// block writes one block and the blocks nested in it.
func (c *converter) block(n ast.Node) error {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return c.element("p", "", n)
	case *ast.Heading:
		// a heading holds plain text, so its marks are dropped. What the
		// blocks cannot hold at all, such as an image, is still refused.
		check := converter{src: c.src, skipped: c.skipped}
		if err := check.inlines(n); err != nil {
			return err
		}

		title := _textEscaper.Replace(c.plain(n))

		// the editor offers no heading below level 3. A deeper one
		// becomes a bold paragraph, so it still reads as a heading but
		// does not end the section of the heading above it.
		if n.Level > _maxHeadingLevel {
			if title == "" {
				c.out.WriteString("<p></p>")

				return nil
			}

			c.out.WriteString("<p><b>" + title + "</b></p>")

			return nil
		}

		fmt.Fprintf(&c.out, "<h%d>%s</h%d>", n.Level, title, n.Level)

		return nil
	case *ast.LinkReferenceDefinition:
		return nil
	case *ast.ThematicBreak:
		c.out.WriteString("<hr/>")

		return nil
	case *ast.Blockquote:
		c.out.WriteString("<blockquote>")

		if err := c.children(n); err != nil {
			return err
		}

		c.out.WriteString("</blockquote>")

		return nil
	case *ast.List:
		return c.list(n)
	case *ast.FencedCodeBlock:
		lang := string(n.Language(c.src))
		if lang == _langMermaid {
			c.raw("mermaid", "", n)

			return nil
		}

		attrs := ""
		if lang != "" {
			attrs = ` language="` + _attrEscaper.Replace(lang) + `"`
		}

		c.raw("pre", attrs, n)

		return nil
	case *ast.CodeBlock:
		c.raw("pre", "", n)

		return nil
	case *ast.HTMLBlock:
		return c.refuse(n, "raw HTML is not supported")
	case *east.Table:
		return c.refuse(n, "tables are not supported")
	default:
		return c.refuse(n, strings.ToLower(n.Kind().String())+" is not supported")
	}
}

// list writes a bullet, numbered or task list. A list is a task list
// when its first entry starts with a check box, and then every entry has
// to.
func (c *converter) list(n *ast.List) error {
	tasks := isTask(n.FirstChild())

	switch {
	case tasks:
		c.out.WriteString("<tasks>")
	case n.IsOrdered() && n.Start > 1:
		fmt.Fprintf(&c.out, `<ol start="%d">`, n.Start)
	case n.IsOrdered():
		c.out.WriteString("<ol>")
	default:
		c.out.WriteString("<ul>")
	}

	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		if isTask(item) != tasks {
			return c.refuse(item, "a list cannot mix tasks and plain entries")
		}

		if err := c.entry(item, tasks); err != nil {
			return err
		}
	}

	switch {
	case tasks:
		c.out.WriteString("</tasks>")
	case n.IsOrdered():
		c.out.WriteString("</ol>")
	default:
		c.out.WriteString("</ul>")
	}

	return nil
}

// entry writes one list entry: its first paragraph is the entry's text,
// and the blocks after it are nested under it.
func (c *converter) entry(item ast.Node, task bool) error {
	name, attrs := "li", ""

	if task {
		name = "task"

		if box, ok := item.FirstChild().FirstChild().(*east.TaskCheckBox); ok && box.IsChecked {
			attrs = ` checked="true"`
		}
	}

	fmt.Fprintf(&c.out, "<%s%s>", name, attrs)

	rest := item.FirstChild()

	switch first := rest.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		if err := c.inlines(first); err != nil {
			return err
		}

		rest = first.NextSibling()
	case nil:
	default:
		// an entry that starts with a block other than text, such as a
		// code block, gets an empty first paragraph.
		c.out.WriteString("<p></p>")
	}

	for ; rest != nil; rest = rest.NextSibling() {
		if err := c.block(rest); err != nil {
			return err
		}
	}

	fmt.Fprintf(&c.out, "</%s>", name)

	return nil
}

// element writes an element that holds inline content.
func (c *converter) element(name, attrs string, n ast.Node) error {
	fmt.Fprintf(&c.out, "<%s%s>", name, attrs)

	if err := c.inlines(n); err != nil {
		return err
	}

	fmt.Fprintf(&c.out, "</%s>", name)

	return nil
}

// raw writes an element that holds the lines of a code block as they
// are.
func (c *converter) raw(name, attrs string, n ast.Node) {
	var body strings.Builder

	lines := n.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		body.Write(seg.Value(c.src))
	}

	content := strings.TrimSuffix(body.String(), "\n")
	content = _rawEscapedClose[name].ReplaceAllString(content, "&amp;${1}lt;/${2}")
	content = _rawClose[name].ReplaceAllString(content, "&lt;/${1}")

	fmt.Fprintf(&c.out, "<%s%s>%s</%s>", name, attrs, content, name)
}

// inlines writes the inline content of n.
func (c *converter) inlines(n ast.Node) error {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if err := c.inline(child); err != nil {
			return err
		}
	}

	return nil
}

// inline writes one inline node and what it holds.
func (c *converter) inline(n ast.Node) error {
	switch n := n.(type) {
	case *ast.Text:
		c.out.WriteString(_textEscaper.Replace(string(resolve(n.Value(c.src)))))

		if n.HardLineBreak() {
			return c.refuse(n, "hard line breaks are not supported")
		}

		if n.SoftLineBreak() {
			c.out.WriteString(" ")
		}

		return nil
	case *ast.String:
		c.out.WriteString(_textEscaper.Replace(string(n.Value)))

		return nil
	case *ast.CodeSpan:
		c.out.WriteString("<code>" + _textEscaper.Replace(c.code(n)) + "</code>")

		return nil
	case *ast.Emphasis:
		tag := "i"
		if n.Level == _strongLevel {
			tag = "b"
		}

		return c.element(tag, "", n)
	case *east.Strikethrough:
		return c.element("s", "", n)
	case *ast.Link:
		return c.element("a", ` href="`+_attrEscaper.Replace(string(n.Destination))+`"`, n)
	case *ast.AutoLink:
		url := string(n.URL(c.src))
		c.out.WriteString(`<a href="` + _attrEscaper.Replace(url) + `">` + _textEscaper.Replace(string(n.Label(c.src))) + "</a>")

		return nil
	case *east.TaskCheckBox:
		return nil
	case *ast.Image:
		return c.refuse(n, "images are not supported")
	case *ast.RawHTML:
		return c.refuse(n, "raw HTML is not supported")
	default:
		return c.refuse(n, strings.ToLower(n.Kind().String())+" is not supported")
	}
}

// plain returns the text n holds, without any marks.
func (c *converter) plain(n ast.Node) string {
	var b strings.Builder

	_ = ast.Walk(n, func(child ast.Node, entering bool) (ast.WalkStatus, error) { //nolint:errcheck // the walker never returns an error
		if !entering {
			return ast.WalkContinue, nil
		}

		switch t := child.(type) {
		case *ast.CodeSpan:
			b.WriteString(c.code(t))

			return ast.WalkSkipChildren, nil
		case *ast.Text:
			b.Write(resolve(t.Value(c.src)))

			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteString(" ")
			}
		case *ast.String:
			b.Write(t.Value)
		default:
		}

		return ast.WalkContinue, nil
	})

	return b.String()
}

// code returns the text of a code span as written. A code span takes no
// escapes, so nothing in it is resolved.
func (c *converter) code(n ast.Node) string {
	var b strings.Builder

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if t, ok := child.(*ast.Text); ok {
			b.Write(t.Value(c.src))
		}
	}

	return b.String()
}

// resolve returns Markdown text with its backslash escapes and its
// character references replaced by the characters they stand for.
func resolve(v []byte) []byte {
	return util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
}

// refuse returns the error for Markdown the blocks cannot hold, naming
// the line n starts on.
func (c *converter) refuse(n ast.Node, reason string) error {
	return errutil.New(
		http.StatusUnprocessableEntity,
		"markdown.unsupported",
		"line %d: %s",
		c.line(n),
		reason,
	)
}

// line returns the line of the caller's Markdown that n starts on.
func (c *converter) line(n ast.Node) int {
	pos := n.Pos()

	if pos < 0 && n.Type() == ast.TypeBlock && n.Lines().Len() > 0 {
		pos = n.Lines().At(0).Start
	}

	// an inline node without a position takes its parent's line.
	if pos < 0 && n.Parent() != nil {
		return c.line(n.Parent())
	}

	pos = max(0, min(pos, len(c.src)))

	return c.skipped + bytes.Count(c.src[:pos], []byte("\n")) + 1
}

// isTask reports whether a list entry starts with a check box.
func isTask(item ast.Node) bool {
	if item == nil || item.FirstChild() == nil {
		return false
	}

	_, ok := item.FirstChild().FirstChild().(*east.TaskCheckBox)

	return ok
}
