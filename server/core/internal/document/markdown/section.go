package markdown

import (
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

// Section returns the part of the blocks under the first top-level
// heading whose text is heading: the heading itself, then every block up
// to the next heading of the same or a higher level. It reports false
// when no heading matches.
func Section(blocks []document.Block, heading string) ([]document.Block, bool) {
	heading = strings.TrimSpace(heading)

	for i, b := range blocks {
		if b.Type != document.BlockNodeHeading || strings.TrimSpace(plainText(b.Content)) != heading {
			continue
		}

		level := b.Attrs.Get(document.AttrLevel).Int()
		end := len(blocks)

		for j := i + 1; j < len(blocks); j++ {
			if blocks[j].Type == document.BlockNodeHeading && blocks[j].Attrs.Get(document.AttrLevel).Int() <= level {
				end = j

				break
			}
		}

		return blocks[i:end], true
	}

	return nil, false
}
