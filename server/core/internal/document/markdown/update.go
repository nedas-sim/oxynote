package markdown

import (
	"errors"
	"slices"
	"strings"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/assistant/markup"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/rs/xid"
)

// TagColor is the colour a tag gets when an update creates it.
const TagColor = "blue"

// _emptyDocument is the markup of a document with no content: the editor
// always holds at least one paragraph.
const _emptyDocument = "<p></p>"

// UpdateInput is the input for replacing a document from Markdown. The
// document ends up matching it exactly.
type UpdateInput struct {
	// Name is the document's display name.
	Name string `json:"name"`

	// Icon is the document's icon. Empty keeps the current icon.
	Icon string `json:"icon"`

	// ParentID is the document's parent. Null puts it at the top level.
	ParentID null.Value[xid.ID] `json:"parentId"`

	// Tags are the names of every tag the document carries. A tag the
	// organization does not have yet is created.
	Tags []string `json:"tags"`

	// Markdown is the document's whole content.
	Markdown string `json:"markdown"`
}

// Validate reports whether the input, once sanitized, can describe a
// document. The Markdown itself is checked by Parse.
func (ui UpdateInput) Validate() error {
	sanitized := ui.sanitize()

	err := document.CreateInput{
		Name:     sanitized.Name,
		Icon:     sanitized.Icon,
		ParentID: sanitized.ParentID,
	}.Validate()
	if err != nil {
		return err
	}

	for _, name := range sanitized.Tags {
		if err := (tag.CreateInput{TagName: name, Color: TagColor}).Validate(); err != nil {
			return err
		}
	}

	return nil
}

// sanitize returns the input with the white space around its name and
// tags removed, and its tags without blanks or repeats.
func (ui UpdateInput) sanitize() UpdateInput {
	ui.Name = strings.TrimSpace(ui.Name)

	tags := make([]string, 0, len(ui.Tags))

	for _, name := range ui.Tags {
		name = strings.TrimSpace(name)
		if name != "" && !slices.Contains(tags, name) {
			tags = append(tags, name)
		}
	}

	ui.Tags = tags

	return ui
}

// Update is what replacing a document from Markdown changes.
type Update struct {
	// Ops are the edits of the live document: its content, name and icon.
	Ops []edit.Operation

	// Move indicates that the document moves to the input's parent.
	Move bool

	// AssignTags are the names of the tags the document starts carrying.
	AssignTags []string

	// UnassignTags are the tags the document stops carrying.
	UnassignTags []xid.ID
}

// Changed reports whether the update changes anything.
func (u Update) Changed() bool {
	return len(u.Ops) > 0 || u.Move || len(u.AssignTags) > 0 || len(u.UnassignTags) > 0
}

// PlanUpdate returns what makes doc, which carries the current tags,
// match the input whose Markdown parsed into blocks. Content counts as
// changed only when its Markdown differs, so uids and marks Markdown
// cannot show do not count. A changed document is replaced whole.
func PlanUpdate(doc document.Document, current []tag.Tag, inp UpdateInput, blocks []document.Block) (Update, error) {
	inp = inp.sanitize()

	var u Update

	if Render(doc.Content.Content) != Render(blocks) {
		ops, err := replaceOps(doc.Content.Content, blocks)
		if err != nil {
			return Update{}, err
		}

		u.Ops = ops
	}

	if doc.DocumentName != inp.Name {
		u.Ops = append(u.Ops, edit.SetName(inp.Name))
	}

	if inp.Icon != "" && doc.Icon != inp.Icon {
		u.Ops = append(u.Ops, edit.SetIcon(inp.Icon))
	}

	u.Move = doc.ParentID != inp.ParentID

	for _, t := range current {
		if !slices.Contains(inp.Tags, t.TagName) {
			u.UnassignTags = append(u.UnassignTags, t.ID)
		}
	}

	for _, name := range inp.Tags {
		if !slices.ContainsFunc(current, func(t tag.Tag) bool { return t.TagName == name }) {
			u.AssignTags = append(u.AssignTags, name)
		}
	}

	return u, nil
}

// replaceOps returns the operations that append the new blocks and then
// delete every stored one, in one batch. The realtime service checks the
// document after each operation, and a document may never be empty, so
// the deletes come last.
func replaceOps(stored, blocks []document.Block) ([]edit.Operation, error) {
	if len(blocks) == 0 {
		empty, err := markup.Build(_emptyDocument, document.RootBlock{})
		if err != nil {
			// NOCOV: the markup is a constant the builder accepts.
			return nil, err
		}

		blocks = empty
	}

	ops := make([]edit.Operation, 0, len(stored)+len(blocks))

	for _, b := range blocks {
		ops = append(ops, edit.Append(b))
	}

	for _, b := range stored {
		uid, ok := b.UID()
		if !ok {
			return nil, errors.New("stored block has no uid")
		}

		ops = append(ops, edit.Delete(uid))
	}

	return ops, nil
}
