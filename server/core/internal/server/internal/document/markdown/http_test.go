package markdown

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	markdownCore "github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	tagCore "github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// fixture is a document, its stored Markdown and its tags, together with
// the mocks a handler test drives.
type fixture struct {
	doc    documentCore.Document
	db     *DBMock
	editor *EditorMock
	tree   *TreeNotifierMock
	tags   *TagNotifierMock
}

// newFixture builds a document under parentID whose default branch holds
// the given Markdown and carries the given tags.
func newFixture(t *testing.T, md string, parentID null.Value[xid.ID], tags ...tagCore.Tag) *fixture {
	t.Helper()

	blocks, err := markdownCore.Parse(md)
	require.NoError(t, err)

	f := &fixture{
		doc: documentCore.Document{
			Branch: documentCore.Branch{
				BranchID:     xid.New(),
				BranchName:   documentCore.DefaultBranch,
				DocumentName: "Page",
				Icon:         "lucide:text",
				Content:      documentCore.RootBlock{Type: documentCore.BlockNodeDoc, Content: blocks},
				Default:      true,
			},
			ID:             xid.New(),
			ParentID:       parentID,
			OrganizationID: "org1",
		},
		editor: &EditorMock{},
		tree:   &TreeNotifierMock{},
		tags:   &TagNotifierMock{},
	}

	f.db = &DBMock{
		FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
			doc := f.doc

			return &doc, nil
		},
		FetchBranchTagsFunc: func(context.Context, string, xid.ID, xid.ID) ([]tagCore.Tag, error) {
			return tags, nil
		},
	}

	return f
}

// handler returns the handler under test, wired to the fixture's mocks.
func (f *fixture) handler() *Handler {
	return NewHandler(slog.New(slog.DiscardHandler), f.db, f.editor, f.tree, f.tags)
}

// request builds a request on the fixture's document with an editor's
// session.
func (f *fixture) request(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, "http://test.com"+target, strings.NewReader(body))
	req = req.WithContext(testutil.AddChiCtx(req.Context(), "documentId", f.doc.ID.String()))

	return req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}))
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	f := newFixture(t, "x", null.Value[xid.ID]{})

	hdl := f.handler()
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Equal(t, f.db, hdl.db)
	assert.Equal(t, f.editor, hdl.editor)
	assert.Equal(t, f.tree, hdl.treeNotif)
	assert.Equal(t, f.tags, hdl.tagNotifier)
}

func Test_Handler_FetchDocumentMarkdown(t *testing.T) {
	t.Parallel()

	const md = "# Doc\n\nIntro.\n\n## Part\n\nInside.\n\n## Other\n\nElse.\n"

	type tcase struct {
		Fixture   *fixture
		Target    string
		NoSession bool
		BadID     bool
		Code      int
		Body      string
		Markdown  string
		Flushes   int
	}

	cc := map[string]func(t *testing.T) tcase{
		"No session in context": func(t *testing.T) tcase {
			return tcase{
				Fixture:   newFixture(t, md, null.Value[xid.ID]{}),
				NoSession: true,
				Code:      http.StatusUnauthorized,
				Body:      `{"code":"account.not_authenticated","message":"not authenticated"}`,
			}
		},
		"Invalid document ID": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.Value[xid.ID]{}),
				BadID:   true,
				Code:    http.StatusNotFound,
			}
		},
		"Unknown document": func(t *testing.T) tcase {
			f := newFixture(t, md, null.Value[xid.ID]{})
			f.db.FetchDocumentFunc = func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				return nil, sql.ErrNoRows
			}

			return tcase{
				Fixture: f,
				Code:    http.StatusNotFound,
				Body:    `{"code":"general","message":"not found"}`,
			}
		},
		"Error returned by Editor.Flush": func(t *testing.T) tcase {
			f := newFixture(t, md, null.Value[xid.ID]{})
			f.editor.FlushFunc = func(context.Context, xid.ID, xid.ID) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Code:    http.StatusInternalServerError,
				Body:    `{"code":"general","message":"internal server error"}`,
				Flushes: 1,
			}
		},
		"Error returned by DB.FetchDocument after the flush": func(t *testing.T) tcase {
			f := newFixture(t, md, null.Value[xid.ID]{})
			calls := 0
			f.db.FetchDocumentFunc = func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				calls++
				if calls > 1 {
					return nil, assert.AnError
				}

				doc := f.doc

				return &doc, nil
			}

			return tcase{
				Fixture: f,
				Code:    http.StatusInternalServerError,
				Body:    `{"code":"general","message":"internal server error"}`,
				Flushes: 1,
			}
		},
		"Heading not found": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.Value[xid.ID]{}),
				Target:  "?heading=Missing",
				Code:    http.StatusNotFound,
				Body:    `{"code":"markdown.heading_not_found","message":"no heading matches"}`,
				Flushes: 1,
			}
		},
		"Whole document": func(t *testing.T) tcase {
			return tcase{
				Fixture:  newFixture(t, md, null.Value[xid.ID]{}),
				Code:     http.StatusOK,
				Markdown: md,
				Flushes:  1,
			}
		},
		"One section": func(t *testing.T) tcase {
			return tcase{
				Fixture:  newFixture(t, md, null.Value[xid.ID]{}),
				Target:   "?heading=Part",
				Code:     http.StatusOK,
				Markdown: "## Part\n\nInside.\n",
				Flushes:  1,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c := cfn(t)
			f := c.Fixture

			req := f.request(http.MethodGet, "/"+c.Target, "")

			if c.BadID {
				req = req.WithContext(testutil.AddChiCtx(req.Context(), "documentId", "nope"))
			}

			if c.NoSession {
				req = httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
			}

			rec := httptest.NewRecorder()
			f.handler().FetchDocumentMarkdown(rec, req)

			assert.Equal(t, c.Code, rec.Code)
			assert.Len(t, f.editor.FlushCalls(), c.Flushes)

			if c.Body != "" {
				assert.JSONEq(t, c.Body, rec.Body.String())
			}

			if c.Code != http.StatusOK {
				return
			}

			var got struct {
				DocumentID xid.ID `json:"documentId"`
				BranchID   xid.ID `json:"branchId"`
				Name       string `json:"name"`
				Icon       string `json:"icon"`
				Markdown   string `json:"markdown"`
			}

			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, f.doc.ID, got.DocumentID)
			assert.Equal(t, f.doc.BranchID, got.BranchID)
			assert.Equal(t, "Page", got.Name)
			assert.Equal(t, "lucide:text", got.Icon)
			assert.Equal(t, c.Markdown, got.Markdown)

			flush := f.editor.FlushCalls()[0]
			assert.Equal(t, f.doc.ID, flush.DocumentID)
			assert.Equal(t, f.doc.BranchID, flush.BranchID)
		})
	}
}

func Test_Handler_UpdateDocumentMarkdown(t *testing.T) {
	t.Parallel()

	const md = "# Doc\n\nBody.\n"

	parentID := xid.New()
	newParentID := xid.New()
	pending := tagCore.Tag{ID: xid.New(), TagName: "pending"}
	architect := tagCore.Summary{ID: xid.New(), TagName: "architect"}

	// body builds the request body for the fixture's document.
	body := func(t *testing.T, parent xid.ID, markdown string, tags ...string) string {
		t.Helper()

		b, err := json.Marshal(markdownCore.UpdateInput{
			Name:     "Page",
			ParentID: null.ValueFrom(parent),
			Tags:     tags,
			Markdown: markdown,
		})
		require.NoError(t, err)

		return string(b)
	}

	type check func(t *testing.T, f *fixture)

	wasApplyCalled := func(count int) check {
		return func(t *testing.T, f *fixture) {
			t.Helper()

			calls := f.editor.ApplyCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, f.doc.ID, call.DocumentID)
				assert.Equal(t, f.doc.BranchID, call.BranchID)
				assert.Equal(t, "u1", call.UserID)
				assert.False(t, call.System)
			}
		}
	}

	wasMoveCalled := func(count int) check {
		return func(t *testing.T, f *fixture) {
			t.Helper()

			calls := f.db.UpdateDocumentParentIDCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, null.ValueFrom(newParentID), call.ParentID)
			}
		}
	}

	wasTreeNotified := func(count int) check {
		return func(t *testing.T, f *fixture) {
			t.Helper()

			assert.Len(t, f.tree.NotifyTreeChangeCalls(), count)
		}
	}

	wasTagsChanged := func(inserts, assigns, unassigns, treeNotifies, branchNotifies int) check {
		return func(t *testing.T, f *fixture) {
			t.Helper()

			assert.Len(t, f.db.InsertTagCalls(), inserts)
			assert.Len(t, f.db.AssignBranchTagCalls(), assigns)
			assert.Len(t, f.db.UnassignBranchTagCalls(), unassigns)
			assert.Len(t, f.tags.NotifyTreeChangeCalls(), treeNotifies)
			assert.Len(t, f.tags.NotifyBranchTagsChangeCalls(), branchNotifies)
		}
	}

	nothingWritten := []check{wasApplyCalled(0), wasMoveCalled(0), wasTreeNotified(0), wasTagsChanged(0, 0, 0, 0, 0)}

	type tcase struct {
		Fixture   *fixture
		Body      string
		NoSession bool
		BadID     bool
		Code      int
		RespJSON  string
		Changed   bool
		Checks    []check
	}

	cc := map[string]func(t *testing.T) tcase{
		"No session in context": func(t *testing.T) tcase {
			return tcase{
				Fixture:   newFixture(t, md, null.ValueFrom(parentID)),
				NoSession: true,
				Code:      http.StatusUnauthorized,
				RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
			}
		},
		"Invalid document ID": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.ValueFrom(parentID)),
				Body:    body(t, parentID, md),
				BadID:   true,
				Code:    http.StatusNotFound,
			}
		},
		"Malformed payload": func(t *testing.T) tcase {
			return tcase{
				Fixture:  newFixture(t, md, null.ValueFrom(parentID)),
				Body:     `{`,
				Code:     http.StatusBadRequest,
				RespJSON: `{"code":"request.invalid_json","message":"invalid JSON body"}`,
			}
		},
		"Invalid input": func(t *testing.T) tcase {
			return tcase{
				Fixture:  newFixture(t, md, null.ValueFrom(parentID)),
				Body:     `{"name":"","markdown":"x"}`,
				Code:     http.StatusBadRequest,
				RespJSON: `{"code":"document.invalid_name","message":"document name cannot be empty"}`,
			}
		},
		"Markdown the blocks cannot hold": func(t *testing.T) tcase {
			return tcase{
				Fixture:  newFixture(t, md, null.ValueFrom(parentID)),
				Body:     body(t, parentID, "| a |\n| - |\n"),
				Code:     http.StatusUnprocessableEntity,
				RespJSON: `{"code":"markdown.unsupported","message":"line 1: tables are not supported"}`,
				Checks:   nothingWritten,
			}
		},
		"Error returned by DB.FetchDocument": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.FetchDocumentFunc = func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				return nil, assert.AnError
			}

			return tcase{
				Fixture:  f,
				Body:     body(t, parentID, md),
				Code:     http.StatusInternalServerError,
				RespJSON: `{"code":"general","message":"internal server error"}`,
				Checks:   nothingWritten,
			}
		},
		"Protected default branch": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.doc.Protected = true

			return tcase{
				Fixture:  f,
				Body:     body(t, parentID, "Changed.\n"),
				Code:     http.StatusForbidden,
				RespJSON: `{"code":"document.branch_protected","message":"a protected branch cannot be changed"}`,
				Checks:   nothingWritten,
			}
		},
		"Error returned by DB.FetchBranchTags": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.FetchBranchTagsFunc = func(context.Context, string, xid.ID, xid.ID) ([]tagCore.Tag, error) {
				return nil, assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md),
				Code:    http.StatusInternalServerError,
				Checks:  nothingWritten,
			}
		},
		"Stored content the plan cannot replace": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.doc.Content.Content[0].Attrs = documentCore.Attributes{}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, "Changed.\n"),
				Code:    http.StatusInternalServerError,
				Checks:  nothingWritten,
			}
		},
		"Nothing differs": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.ValueFrom(parentID), pending),
				Body:    body(t, parentID, "# Doc\n\nBody.", "pending"),
				Code:    http.StatusOK,
				Changed: false,
				Checks:  nothingWritten,
			}
		},
		"Content differs": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.ValueFrom(parentID)),
				Body:    body(t, parentID, "New body.\n"),
				Code:    http.StatusOK,
				Changed: true,
				Checks: []check{
					wasApplyCalled(1),
					func(t *testing.T, f *fixture) {
						t.Helper()

						ops := f.editor.ApplyCalls()[0].Ops
						require.Len(t, ops, 3)
						assert.Equal(t, "append", ops[0].Kind)
						assert.Equal(t, "delete", ops[1].Kind)
						assert.Equal(t, "delete", ops[2].Kind)
					},
					wasMoveCalled(0),
					wasTreeNotified(1),
					wasTagsChanged(0, 0, 0, 0, 0),
				},
			}
		},
		"Error returned by Editor.Apply": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.editor.ApplyFunc = func(context.Context, xid.ID, xid.ID, []edit.Operation, string, bool) (edit.Result, error) {
				return edit.Result{}, assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, "New body.\n"),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasApplyCalled(1), wasMoveCalled(0), wasTreeNotified(0)},
			}
		},
		"Edit refused by the realtime service": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.editor.ApplyFunc = func(context.Context, xid.ID, xid.ID, []edit.Operation, string, bool) (edit.Result, error) {
				return edit.Result{Errors: []edit.OpError{{Index: 2, Message: "invalid block"}}}, nil
			}

			return tcase{
				Fixture:  f,
				Body:     body(t, parentID, "New body.\n"),
				Code:     http.StatusUnprocessableEntity,
				RespJSON: `{"code":"markdown.refused","message":"nothing was applied; operation 3: invalid block"}`,
				Checks:   []check{wasApplyCalled(1), wasMoveCalled(0), wasTreeNotified(0)},
			}
		},
		"Unknown parent": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.CheckDocumentExistsFunc = func(context.Context, xid.ID, string) error {
				return sql.ErrNoRows
			}

			return tcase{
				Fixture:  f,
				Body:     body(t, newParentID, "New body.\n"),
				Code:     http.StatusUnprocessableEntity,
				RespJSON: `{"code":"document.unknown_parent","message":"parent document not found"}`,
				Checks:   nothingWritten,
			}
		},
		"Error returned by DB.CheckDocumentExists": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.CheckDocumentExistsFunc = func(context.Context, xid.ID, string) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, newParentID, md),
				Code:    http.StatusInternalServerError,
				Checks:  nothingWritten,
			}
		},
		"Error returned by DB.CheckDocumentCycle": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.CheckDocumentCycleFunc = func(context.Context, xid.ID, xid.ID, string) (bool, error) {
				return false, assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, newParentID, md),
				Code:    http.StatusInternalServerError,
				Checks:  nothingWritten,
			}
		},
		"Parent under the document itself": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.CheckDocumentCycleFunc = func(context.Context, xid.ID, xid.ID, string) (bool, error) {
				return true, nil
			}

			return tcase{
				Fixture:  f,
				Body:     body(t, newParentID, md),
				Code:     http.StatusUnprocessableEntity,
				RespJSON: `{"code":"document.cyclic_parent","message":"a document cannot move under itself"}`,
				Checks:   nothingWritten,
			}
		},
		"Error returned by DB.UpdateDocumentParentID": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.UpdateDocumentParentIDFunc = func(context.Context, xid.ID, null.Value[xid.ID], string) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, newParentID, md),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasApplyCalled(0), wasMoveCalled(1), wasTreeNotified(0)},
			}
		},
		"Move to the top level": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.ValueFrom(parentID)),
				Body:    `{"name":"Page","markdown":"# Doc\n\nBody.\n"}`,
				Code:    http.StatusOK,
				Changed: true,
				Checks: []check{
					wasApplyCalled(0),
					func(t *testing.T, f *fixture) {
						t.Helper()

						calls := f.db.UpdateDocumentParentIDCalls()
						require.Len(t, calls, 1)
						assert.False(t, calls[0].ParentID.Valid)
						assert.Empty(t, f.db.CheckDocumentExistsCalls())
					},
					wasTreeNotified(2),
				},
			}
		},
		"Move under another parent": func(t *testing.T) tcase {
			return tcase{
				Fixture: newFixture(t, md, null.ValueFrom(parentID)),
				Body:    body(t, newParentID, md),
				Code:    http.StatusOK,
				Changed: true,
				Checks: []check{
					wasApplyCalled(0),
					wasMoveCalled(1),
					func(t *testing.T, f *fixture) {
						t.Helper()

						calls := f.tree.NotifyTreeChangeCalls()
						require.Len(t, calls, 2)
						assert.Equal(t, null.ValueFrom(parentID), calls[0].ParentID)
						assert.Equal(t, null.ValueFrom(newParentID), calls[1].ParentID)
					},
					wasTagsChanged(0, 0, 0, 0, 0),
				},
			}
		},
		"Error returned by DB.FetchTagTree": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.FetchTagTreeFunc = func(context.Context, string, string) (tagCore.Summaries, error) {
				return nil, assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md, "pending"),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasTagsChanged(0, 0, 0, 0, 0)},
			}
		},
		"Error returned by DB.InsertTag": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.InsertTagFunc = func(context.Context, tagCore.Tag) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md, "pending"),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasTagsChanged(1, 0, 0, 0, 0)},
			}
		},
		"Error returned by DB.AssignBranchTag": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.AssignBranchTagFunc = func(context.Context, string, xid.ID, xid.ID, xid.ID) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md, "pending"),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasTagsChanged(1, 1, 0, 0, 0)},
			}
		},
		"Error returned by DB.UnassignBranchTag": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID), pending)
			f.db.UnassignBranchTagFunc = func(context.Context, string, xid.ID, xid.ID, xid.ID) error {
				return assert.AnError
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md),
				Code:    http.StatusInternalServerError,
				Checks:  []check{wasTagsChanged(0, 0, 1, 0, 0)},
			}
		},
		"Tags become the exact set": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID), pending)
			f.db.FetchTagTreeFunc = func(context.Context, string, string) (tagCore.Summaries, error) {
				return tagCore.Summaries{architect}, nil
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md, "architect", "concluded"),
				Code:    http.StatusOK,
				Changed: true,
				Checks: []check{
					wasApplyCalled(0),
					wasMoveCalled(0),
					wasTagsChanged(1, 2, 1, 1, 1),
					func(t *testing.T, f *fixture) {
						t.Helper()

						inserted := f.db.InsertTagCalls()[0].T
						assert.Equal(t, "concluded", inserted.TagName)
						assert.Equal(t, markdownCore.TagColor, inserted.Color)
						assert.Equal(t, "org1", inserted.OrganizationID)

						assigns := f.db.AssignBranchTagCalls()
						assert.Equal(t, architect.ID, assigns[0].TagID)
						assert.Equal(t, inserted.ID, assigns[1].TagID)
						assert.Equal(t, f.doc.BranchID, assigns[0].BranchID)
						assert.Equal(t, pending.ID, f.db.UnassignBranchTagCalls()[0].TagID)
					},
				},
			}
		},
		"Known tags need no tag tree notice": func(t *testing.T) tcase {
			f := newFixture(t, md, null.ValueFrom(parentID))
			f.db.FetchTagTreeFunc = func(context.Context, string, string) (tagCore.Summaries, error) {
				return tagCore.Summaries{architect}, nil
			}

			return tcase{
				Fixture: f,
				Body:    body(t, parentID, md, "architect"),
				Code:    http.StatusOK,
				Changed: true,
				Checks:  []check{wasTagsChanged(0, 1, 0, 0, 1)},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c := cfn(t)
			f := c.Fixture

			req := f.request(http.MethodPut, "/", c.Body)

			if c.BadID {
				req = req.WithContext(testutil.AddChiCtx(req.Context(), "documentId", "nope"))
			}

			if c.NoSession {
				req = httptest.NewRequest(http.MethodPut, "http://test.com/", strings.NewReader(c.Body))
			}

			rec := httptest.NewRecorder()
			f.handler().UpdateDocumentMarkdown(rec, req)

			assert.Equal(t, c.Code, rec.Code, rec.Body.String())

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			for _, ch := range c.Checks {
				ch(t, f)
			}

			if c.Code != http.StatusOK {
				return
			}

			var got struct {
				DocumentID xid.ID `json:"documentId"`
				BranchID   xid.ID `json:"branchId"`
				Changed    bool   `json:"changed"`
			}

			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.Equal(t, f.doc.ID, got.DocumentID)
			assert.Equal(t, f.doc.BranchID, got.BranchID)
			assert.Equal(t, c.Changed, got.Changed)
		})
	}
}

func Test_tagIDByName(t *testing.T) {
	t.Parallel()

	id := xid.New()
	tags := tagCore.Summaries{{ID: id, TagName: "pending"}}

	got, found := tagIDByName(tags, "pending")
	assert.True(t, found)
	assert.Equal(t, id, got)

	_, found = tagIDByName(tags, "missing")
	assert.False(t, found)
}
