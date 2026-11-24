package markdown

import (
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_UpdateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input UpdateInput
		Err   error
	}{
		"Missing name": {
			Input: UpdateInput{Name: "  "},
			Err:   document.ErrInvalidName,
		},
		"Unknown icon": {
			Input: UpdateInput{Name: "Page", Icon: "nope:nope"},
			Err:   document.ErrInvalidIcon,
		},
		"Tag name too long": {
			Input: UpdateInput{Name: "Page", Tags: []string{strings.Repeat("a", 65)}},
			Err:   tag.ErrTagNameTooLong,
		},
		"Blank tags are dropped": {
			Input: UpdateInput{Name: "Page", Tags: []string{" ", "pending"}},
		},
		"Valid input": {
			Input: UpdateInput{Name: " Page ", Markdown: "# x"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_UpdateInput_sanitize(t *testing.T) {
	t.Parallel()

	inp := UpdateInput{Name: " Page ", Tags: []string{" pending ", "", "architect", "pending"}}

	assert.Equal(t, UpdateInput{Name: "Page", Tags: []string{"pending", "architect"}}, inp.sanitize())
	assert.Equal(t, " Page ", inp.Name)
}

func Test_Update_Changed(t *testing.T) {
	t.Parallel()

	assert.False(t, Update{}.Changed())
	assert.True(t, Update{Ops: []edit.Operation{edit.SetName("x")}}.Changed())
	assert.True(t, Update{Move: true}.Changed())
	assert.True(t, Update{AssignTags: []string{"a"}}.Changed())
	assert.True(t, Update{UnassignTags: []xid.ID{xid.New()}}.Changed())
}

func Test_PlanUpdate(t *testing.T) {
	t.Parallel()

	parentID := xid.New()
	pending := tag.Tag{ID: xid.New(), TagName: "pending"}
	architect := tag.Tag{ID: xid.New(), TagName: "architect"}

	stored, err := Parse("# Title\n\nBody text.\n")
	require.NoError(t, err)

	doc := document.Document{
		DocumentName: "Page",
		Icon:         "lucide:text",
		Content:      document.RootBlock{Type: document.BlockNodeDoc, Content: stored},
		ParentID:     null.ValueFrom(parentID),
	}

	same := UpdateInput{Name: "Page", ParentID: null.ValueFrom(parentID), Tags: []string{"pending"}, Markdown: "# Title\n\nBody text.\n"}

	type tcase struct {
		Doc     document.Document
		Current []tag.Tag
		Input   UpdateInput
		Check   func(t *testing.T, u Update)
		Err     error
	}

	cc := map[string]tcase{
		"Nothing differs": {
			Doc:     doc,
			Current: []tag.Tag{pending},
			Input: func() UpdateInput {
				inp := same
				inp.Name = " Page "
				inp.Markdown = "# Title\n\nBody\ntext.\n"

				return inp
			}(),
			Check: func(t *testing.T, u Update) {
				t.Helper()

				assert.False(t, u.Changed())
			},
		},
		"Content differs": {
			Doc:     doc,
			Current: []tag.Tag{pending},
			Input: func() UpdateInput {
				inp := same
				inp.Markdown = "New body.\n\n- one\n"

				return inp
			}(),
			Check: func(t *testing.T, u Update) {
				t.Helper()

				require.Len(t, u.Ops, 4)
				assert.Equal(t, "delete", u.Ops[0].Kind)
				assert.Equal(t, "delete", u.Ops[1].Kind)
				assert.Equal(t, "append", u.Ops[2].Kind)
				assert.Equal(t, document.BlockNodeParagraph, u.Ops[2].Block.Type)
				assert.Equal(t, document.BlockNodeBulletList, u.Ops[3].Block.Type)

				uid, _ := stored[0].UID()
				assert.Equal(t, uid, u.Ops[0].BlockUID)
			},
		},
		"Empty content keeps one paragraph": {
			Doc:     doc,
			Current: []tag.Tag{pending},
			Input: func() UpdateInput {
				inp := same
				inp.Markdown = ""

				return inp
			}(),
			Check: func(t *testing.T, u Update) {
				t.Helper()

				require.Len(t, u.Ops, 3)
				assert.Equal(t, "append", u.Ops[2].Kind)
				assert.Equal(t, document.BlockNodeParagraph, u.Ops[2].Block.Type)
			},
		},
		"Stored block without a uid": {
			Doc: func() document.Document {
				d := doc
				d.Content = document.RootBlock{Content: []document.Block{{Type: document.BlockNodeParagraph, Content: []document.Block{{Type: document.BlockNodeText, Text: "x"}}}}}

				return d
			}(),
			Input: same,
			Err:   assert.AnError,
		},
		"Name, icon, parent and tags differ": {
			Doc:     doc,
			Current: []tag.Tag{pending, architect},
			Input: UpdateInput{
				Name:     "Renamed",
				Icon:     "lucide:rocket",
				Tags:     []string{"concluded", "architect"},
				Markdown: same.Markdown,
			},
			Check: func(t *testing.T, u Update) {
				t.Helper()

				assert.Equal(t, []edit.Operation{edit.SetName("Renamed"), edit.SetIcon("lucide:rocket")}, u.Ops)
				assert.True(t, u.Move)
				assert.Equal(t, []string{"concluded"}, u.AssignTags)
				assert.Equal(t, []xid.ID{pending.ID}, u.UnassignTags)
			},
		},
		"Empty icon keeps the current one": {
			Doc:     doc,
			Current: []tag.Tag{pending},
			Input: func() UpdateInput {
				inp := same
				inp.Icon = ""

				return inp
			}(),
			Check: func(t *testing.T, u Update) {
				t.Helper()

				assert.Empty(t, u.Ops)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			blocks, err := Parse(c.Input.Markdown)
			require.NoError(t, err)

			u, err := PlanUpdate(c.Doc, c.Current, c.Input, blocks)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			c.Check(t, u)
		})
	}
}

func Test_replaceOps(t *testing.T) {
	t.Parallel()

	stored, err := Parse("one\n\ntwo\n")
	require.NoError(t, err)

	blocks, err := Parse("three\n")
	require.NoError(t, err)

	ops, err := replaceOps(stored, blocks)
	require.NoError(t, err)

	first, _ := stored[0].UID()
	second, _ := stored[1].UID()

	assert.Equal(t, []edit.Operation{edit.Delete(first), edit.Delete(second), edit.Append(blocks[0])}, ops)
}
