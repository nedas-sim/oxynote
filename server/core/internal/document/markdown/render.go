package markdown

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

// Mark names, as the editor stores them.
const (
	_markLink   = "link"
	_markBold   = "bold"
	_markItalic = "italic"
	_markStrike = "strike"
	_markCode   = "code"
)

// _markOrder is the order marks nest in, outermost first. Marks not
// listed, such as underline, have no Markdown form and are dropped.
var _markOrder = []string{_markLink, _markBold, _markItalic, _markStrike}

// _markDelims maps each mark to the text that opens it. A link closes
// with its target, the others with the same text.
var _markDelims = map[string]string{
	_markLink:   "[",
	_markBold:   "**",
	_markItalic: "*",
	_markStrike: "~~",
}

// _inlineEscaper escapes the characters that start Markdown syntax
// anywhere in a line.
var _inlineEscaper = strings.NewReplacer(
	`\`, `\\`,
	"`", "\\`",
	"*", `\*`,
	"_", `\_`,
	"[", `\[`,
	"]", `\]`,
	"<", `\<`,
	"~", `\~`,
	"&", `\&`,
)

// _blockStart matches text that would start a block if it began a line:
// a heading, a quote, a list, a rule or a setext underline.
var _blockStart = regexp.MustCompile(`^(?:[#>+=-]|\d+[.)])`)

// _backticks matches a run of backticks.
var _backticks = regexp.MustCompile("`+")

// Render returns the Markdown for the given blocks. It round-trips what
// Parse accepts: parsing the result gives the same blocks, uids aside. A
// block with no Markdown form becomes an HTML comment naming its type.
func Render(blocks []document.Block) string {
	out := renderBlocks(blocks)
	if out == "" {
		return ""
	}

	return out + "\n"
}

// renderBlocks returns the Markdown for a run of blocks, a blank line
// apart.
func renderBlocks(blocks []document.Block) string {
	parts := make([]string, 0, len(blocks))

	// two lists in a row with the same marker would read back as one
	// list, so every other list in a row takes the other marker.
	alternate := false

	for i, b := range blocks {
		if !isList(b.Type) {
			alternate = false
		} else if i > 0 && isList(blocks[i-1].Type) {
			alternate = !alternate
		}

		parts = append(parts, renderListBlock(b, alternate))
	}

	return strings.Join(parts, "\n\n")
}

// renderListBlock returns the Markdown for one block. A list takes its
// other marker when alternate is set.
func renderListBlock(b document.Block, alternate bool) string {
	if !alternate {
		return renderBlock(b)
	}

	switch b.Type {
	case document.BlockNodeOrderedList:
		start := max(b.Attrs.Get(document.AttrStart).Int(), 1)

		return renderList(b.Content, func(i int) string { return strconv.Itoa(start+i) + ") " })
	default:
		return renderList(b.Content, func(int) string { return "* " })
	}
}

// renderBlock returns the Markdown for one block and what it holds.
func renderBlock(b document.Block) string {
	switch b.Type {
	case document.BlockNodeParagraph:
		return renderInline(b.Content)
	case document.BlockNodeHeading:
		level := min(max(b.Attrs.Get(document.AttrLevel).Int(), 1), _maxHeadingLevel)

		return strings.Repeat("#", level) + " " + escapeLine(plainText(b.Content))
	case document.BlockNodeBlockquote:
		return prefixLines(renderBlocks(b.Content), "> ", ">")
	case document.BlockNodeBulletList, document.BlockNodeTaskList:
		return renderList(b.Content, func(int) string { return "- " })
	case document.BlockNodeOrderedList:
		start := max(b.Attrs.Get(document.AttrStart).Int(), 1)

		return renderList(b.Content, func(i int) string { return strconv.Itoa(start+i) + ". " })
	case document.BlockNodeHorizontalRule:
		return "---"
	case document.BlockNodeCodeBlock:
		return fence(b.Attrs.Get(document.AttrLanguage).String(), plainText(b.Content))
	case document.BlockNodeTitledCodeBlock:
		return renderBlock(b.FirstChild(document.BlockNodeCodeBlock))
	case document.BlockNodeMermaidBlock:
		return fence(_langMermaid, plainText(b.Content))
	default:
		return "<!-- oxynote:" + string(b.Type) + " -->"
	}
}

// renderList returns the entries of a list, each after the marker the
// given function returns for its index.
func renderList(items []document.Block, marker func(int) string) string {
	lines := make([]string, 0, len(items))

	for i, item := range items {
		m := marker(i)

		if item.Type == document.BlockNodeTaskItem {
			box := "[ ] "
			if item.Attrs.Get(document.AttrChecked).Bool() {
				box = "[x] "
			}

			m += box
		}

		lines = append(lines, renderEntry(item, m))
	}

	return strings.Join(lines, "\n")
}

// renderEntry returns one list entry: its first paragraph after the
// marker, then the blocks nested under it, indented to the marker's
// text.
func renderEntry(item document.Block, marker string) string {
	text := ""
	nested := item.Content

	if len(nested) > 0 && nested[0].Type == document.BlockNodeParagraph {
		text = renderInline(nested[0].Content)
		nested = nested[1:]
	}

	indent := strings.Repeat(" ", len(marker))

	var b strings.Builder

	b.WriteString(strings.TrimRight(marker+text, " "))

	for i, child := range nested {
		sep := "\n\n"

		// a nested list can follow its entry's text directly. Any other
		// block needs a blank line, or it would join the text. An entry
		// without text is the exception, because a bare marker and then a
		// blank line ends the entry.
		if isList(child.Type) || (i == 0 && text == "") {
			sep = "\n"
		}

		b.WriteString(sep)
		b.WriteString(prefixLines(renderBlock(child), indent, ""))
	}

	return b.String()
}

// renderInline returns the Markdown for a run of text nodes. Marks open
// and close around the shortest run that carries them, and white space
// stays outside a mark, so Markdown reads each one back.
func renderInline(content []document.Block) string {
	var (
		b       strings.Builder
		open    []document.Mark
		pending string
	)

	closeTo := func(keep int) {
		for i := len(open) - 1; i >= keep; i-- {
			b.WriteString(closing(open[i]))
		}

		open = open[:keep]
	}

	first := true

	for _, node := range content {
		if node.Type != document.BlockNodeText || node.Text == "" {
			continue
		}

		marks, code := orderedMarks(node.Marks)

		// keep the marks this node shares with the open ones, in order.
		keep := 0
		for keep < len(open) && keep < len(marks) && open[keep].Equal(marks[keep]) {
			keep++
		}

		closeTo(keep)

		lead, core, trail := splitSpace(node.Text)

		b.WriteString(pending)
		b.WriteString(lead)

		for _, m := range marks[keep:] {
			b.WriteString(_markDelims[m.Type])
			open = append(open, m)
		}

		switch {
		case code:
			b.WriteString(codeSpan(core))
		case first && lead == "":
			b.WriteString(escapeLine(core))
		default:
			b.WriteString(_inlineEscaper.Replace(core))
		}

		pending = trail
		first = false
	}

	closeTo(0)
	b.WriteString(pending)

	return strings.TrimSpace(b.String())
}

// orderedMarks returns the marks Markdown can write, in nesting order,
// and whether the text is code.
func orderedMarks(marks []document.Mark) ([]document.Mark, bool) {
	res := make([]document.Mark, 0, len(marks))
	code := false

	for _, typ := range _markOrder {
		for _, m := range marks {
			if m.Type == typ {
				res = append(res, m)
			}
		}
	}

	for _, m := range marks {
		code = code || m.Type == _markCode
	}

	return res, code
}

// closing returns the text that closes a mark.
func closing(m document.Mark) string {
	if m.Type != _markLink {
		return _markDelims[m.Type]
	}

	href := m.Attrs.Get("href").String()
	if strings.ContainsAny(href, " ()<>") {
		href = "<" + strings.NewReplacer("<", `\<`, ">", `\>`).Replace(href) + ">"
	}

	return "](" + href + ")"
}

// codeSpan returns text as a code span, fenced by more backticks than
// any run it holds.
func codeSpan(text string) string {
	longest := 0
	for _, run := range _backticks.FindAllString(text, -1) {
		longest = max(longest, len(run))
	}

	ticks := strings.Repeat("`", longest+1)

	// a span that starts or ends with a backtick needs a space inside its
	// fence, which Markdown strips again.
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		return ticks + " " + text + " " + ticks
	}

	return ticks + text + ticks
}

// fence returns text as a fenced code block, fenced by more backticks
// than any run it holds.
func fence(lang, text string) string {
	longest := 2
	for _, run := range _backticks.FindAllString(text, -1) {
		longest = max(longest, len(run))
	}

	ticks := strings.Repeat("`", longest+1)

	return ticks + lang + "\n" + text + "\n" + ticks
}

// plainText returns the text of a run of text nodes, without marks.
func plainText(content []document.Block) string {
	var b strings.Builder

	for _, node := range content {
		b.WriteString(node.Text)
	}

	return b.String()
}

// escapeLine escapes text that starts a line: the inline syntax, and a
// first character that would start a block.
func escapeLine(text string) string {
	text = _inlineEscaper.Replace(text)

	loc := _blockStart.FindStringIndex(text)
	if loc == nil {
		return text
	}

	// the character to escape is the marker itself, which for a number is
	// its last character.
	at := loc[1] - 1

	return text[:at] + `\` + text[at:]
}

// splitSpace splits text into its leading white space, the rest, and
// its trailing white space.
func splitSpace(text string) (string, string, string) {
	core := strings.TrimLeftFunc(text, unicode.IsSpace)
	lead := text[:len(text)-len(core)]
	trimmed := strings.TrimRightFunc(core, unicode.IsSpace)

	return lead, trimmed, core[len(trimmed):]
}

// prefixLines puts prefix before every line of text. An empty line gets
// blank instead.
func prefixLines(text, prefix, blank string) string {
	lines := strings.Split(text, "\n")

	for i, line := range lines {
		if line == "" {
			lines[i] = blank

			continue
		}

		lines[i] = prefix + line
	}

	return strings.Join(lines, "\n")
}

// isList reports whether a block type is a list.
func isList(typ document.BlockNodeType) bool {
	return slices.Contains([]document.BlockNodeType{
		document.BlockNodeBulletList,
		document.BlockNodeOrderedList,
		document.BlockNodeTaskList,
	}, typ)
}
