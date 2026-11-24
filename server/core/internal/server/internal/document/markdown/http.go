// Package markdown provides HTTP handlers for reading and replacing a
// document's default branch as Markdown.
package markdown

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	markdownCore "github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	tagCore "github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

var (
	// _errBranchProtected is returned when the default branch is
	// protected, so only its reviewers' merges may change it.
	_errBranchProtected = errutil.New(http.StatusConflict, "document.branch_protected", "the default branch is protected")

	// _errHeadingNotFound is returned when no heading matches the one
	// asked for.
	_errHeadingNotFound = errutil.New(http.StatusNotFound, "markdown.heading_not_found", "no heading matches")

	// _errUnknownParent is returned when the parent is not a document of
	// the organization.
	_errUnknownParent = errutil.New(http.StatusUnprocessableEntity, "document.unknown_parent", "parent document not found")

	// _errCyclicParent is returned when the parent is the document itself
	// or lies under it.
	_errCyclicParent = errutil.New(http.StatusUnprocessableEntity, "document.cyclic_parent", "a document cannot move under itself")
)

// Handler holds dependencies required for Markdown operations.
type Handler struct {
	log         *slog.Logger
	db          DB
	editor      Editor
	treeNotif   TreeNotifier
	tagNotifier TagNotifier
}

// NewHandler creates a new Markdown handling instance.
func NewHandler(log *slog.Logger, db DB, editor Editor, treeNotif TreeNotifier, tagNotifier TagNotifier) *Handler {
	return &Handler{
		log:         log.With("component", "markdown-handler"),
		db:          db,
		editor:      editor,
		treeNotif:   treeNotif,
		tagNotifier: tagNotifier,
	}
}

// FetchDocumentMarkdown handles reading the default branch of the path
// document as Markdown, or only the section under the heading the
// heading query names.
func (h *Handler) FetchDocumentMarkdown(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.fetchFlushed(r.Context(), documentID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	blocks := doc.Content.Content

	if heading := r.URL.Query().Get("heading"); heading != "" {
		section, found := markdownCore.Section(blocks, heading)
		if !found {
			httpserver.RespondError(h.log, w, _errHeadingNotFound)
			return
		}

		blocks = section
	}

	httpserver.Respond(h.log, w, struct {
		DocumentID xid.ID             `json:"documentId"`
		BranchID   xid.ID             `json:"branchId"`
		Name       string             `json:"name"`
		Icon       string             `json:"icon"`
		ParentID   null.Value[xid.ID] `json:"parentId"`
		Markdown   string             `json:"markdown"`
	}{
		DocumentID: doc.ID,
		BranchID:   doc.BranchID,
		Name:       doc.DocumentName,
		Icon:       doc.Icon,
		ParentID:   doc.ParentID,
		Markdown:   markdownCore.Render(blocks),
	}, http.StatusOK)
}

// UpdateDocumentMarkdown handles replacing the default branch of the
// path document from Markdown, together with its name, icon, parent and
// tags. Sending what the document already holds changes nothing.
func (h *Handler) UpdateDocumentMarkdown(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp markdownCore.UpdateInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = inp.Validate(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	blocks, err := markdownCore.Parse(inp.Markdown)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	changed, doc, err := h.update(r.Context(), session, documentID, inp, blocks)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, struct {
		DocumentID xid.ID `json:"documentId"`
		BranchID   xid.ID `json:"branchId"`
		Changed    bool   `json:"changed"`
	}{
		DocumentID: doc.ID,
		BranchID:   doc.BranchID,
		Changed:    changed,
	}, http.StatusOK)
}

// update makes the document match the input and reports whether it had
// to change anything. Everything that can refuse the input is checked
// before the first write, so a refusal leaves the document as it was.
func (h *Handler) update(
	ctx context.Context,
	session auth.Session,
	documentID xid.ID,
	inp markdownCore.UpdateInput,
	blocks []documentCore.Block,
) (bool, *documentCore.Document, error) {
	org := session.ActiveOrganizationID

	doc, err := h.fetchFlushed(ctx, documentID, org)
	if err != nil {
		return false, nil, err
	}

	if doc.Protected {
		return false, nil, _errBranchProtected
	}

	current, err := h.db.FetchBranchTags(ctx, org, doc.ID, doc.BranchID)
	if err != nil {
		return false, nil, fmt.Errorf("fetching tags: %w", err)
	}

	plan, err := markdownCore.PlanUpdate(*doc, current, inp, blocks)
	if err != nil {
		return false, nil, err
	}

	if !plan.Changed() {
		return false, doc, nil
	}

	if plan.Move {
		if err = h.checkParent(ctx, doc.ID, inp.ParentID, org); err != nil {
			return false, nil, err
		}
	}

	if len(plan.Ops) > 0 {
		res, aerr := h.editor.Apply(ctx, doc.ID, doc.BranchID, plan.Ops, session.UserID, false)
		if aerr != nil {
			return false, nil, fmt.Errorf("applying the edit: %w", aerr)
		}

		if rerr := res.Err(len(plan.Ops)); rerr != nil {
			return false, nil, errutil.New(http.StatusUnprocessableEntity, "markdown.refused", "%s", rerr.Error())
		}

		h.treeNotif.NotifyTreeChange(org, doc.ParentID)
	}

	if plan.Move {
		if err = h.db.UpdateDocumentParentID(ctx, doc.ID, inp.ParentID, org); err != nil {
			return false, nil, fmt.Errorf("updating parent: %w", err)
		}

		h.treeNotif.NotifyTreeChange(org, doc.ParentID)
		h.treeNotif.NotifyTreeChange(org, inp.ParentID)
	}

	if err = h.syncTags(ctx, session, doc, plan); err != nil {
		return false, nil, err
	}

	return true, doc, nil
}

// fetchFlushed fetches the document's default branch once the realtime
// service has stored what its editors hold.
func (h *Handler) fetchFlushed(ctx context.Context, documentID xid.ID, org string) (*documentCore.Document, error) {
	doc, err := h.db.FetchDocument(ctx, documentID, org, documentCore.DefaultBranch)
	if err != nil {
		return nil, err
	}

	if err = h.editor.Flush(ctx, doc.ID, doc.BranchID); err != nil {
		return nil, fmt.Errorf("flushing the branch: %w", err)
	}

	return h.db.FetchDocument(ctx, documentID, org, documentCore.DefaultBranch)
}

// checkParent refuses a parent the organization does not have, and one
// that is the document or lies under it. A null parent is the top level.
func (h *Handler) checkParent(ctx context.Context, documentID xid.ID, parentID null.Value[xid.ID], org string) error {
	if !parentID.Valid {
		return nil
	}

	if err := h.db.CheckDocumentExists(ctx, parentID.V, org); err != nil {
		if errutil.IsNotFound(err) {
			return _errUnknownParent
		}

		return fmt.Errorf("checking parent: %w", err)
	}

	cycle, err := h.db.CheckDocumentCycle(ctx, documentID, parentID.V, org)
	if err != nil {
		return fmt.Errorf("checking parent: %w", err)
	}

	if cycle {
		return _errCyclicParent
	}

	return nil
}

// syncTags makes the branch carry exactly the planned tags, creating the
// ones the organization does not have yet.
func (h *Handler) syncTags(ctx context.Context, session auth.Session, doc *documentCore.Document, plan markdownCore.Update) error {
	if len(plan.AssignTags) == 0 && len(plan.UnassignTags) == 0 {
		return nil
	}

	org := session.ActiveOrganizationID

	known, err := h.db.FetchTagTree(ctx, org, session.UserID)
	if err != nil {
		return fmt.Errorf("fetching tags: %w", err)
	}

	created := false

	for _, name := range plan.AssignTags {
		id, found := tagIDByName(known, name)

		if !found {
			t, terr := tagCore.NewTag(tagCore.CreateInput{TagName: name, Color: markdownCore.TagColor}, org, session.UserID)
			if terr != nil {
				// NOCOV: UpdateInput.Validate already checked every name.
				return terr
			}

			if err = h.db.InsertTag(ctx, t); err != nil {
				return fmt.Errorf("creating tag: %w", err)
			}

			id = t.ID
			created = true
		}

		if err = h.db.AssignBranchTag(ctx, org, doc.ID, doc.BranchID, id); err != nil {
			return fmt.Errorf("assigning tag: %w", err)
		}
	}

	for _, id := range plan.UnassignTags {
		if err = h.db.UnassignBranchTag(ctx, org, doc.ID, doc.BranchID, id); err != nil {
			return fmt.Errorf("unassigning tag: %w", err)
		}
	}

	if created {
		h.tagNotifier.NotifyTreeChange(org)
	}

	h.tagNotifier.NotifyBranchTagsChange(org, doc.ID, doc.BranchID)

	return nil
}

// tagIDByName returns the id of the tag with the given name.
func tagIDByName(tags tagCore.Summaries, name string) (xid.ID, bool) {
	for _, t := range tags {
		if t.TagName == name {
			return t.ID, true
		}
	}

	return xid.ID{}, false
}

// DB is an interface that handles communication with the database of
// documents and their tags.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	DocumentDB
	TagReadDB
	TagWriteDB
}

// DocumentDB reads and moves documents.
type DocumentDB interface {
	// FetchDocument should fetch the named branch of a document of the
	// organization.
	FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*documentCore.Document, error)

	// CheckDocumentExists should report whether the organization has
	// the document.
	CheckDocumentExists(ctx context.Context, id xid.ID, organizationID string) error

	// CheckDocumentCycle should report whether the parent is the
	// document or lies under it.
	CheckDocumentCycle(ctx context.Context, id, parentID xid.ID, organizationID string) (bool, error)

	// UpdateDocumentParentID should move the document under the parent.
	UpdateDocumentParentID(ctx context.Context, id xid.ID, parentID null.Value[xid.ID], organizationID string) error
}

// TagReadDB reads tags.
type TagReadDB interface {
	// FetchBranchTags should fetch the tags a branch carries.
	FetchBranchTags(ctx context.Context, organizationID string, documentID, branchID xid.ID) ([]tagCore.Tag, error)

	// FetchTagTree should fetch every tag of the organization.
	FetchTagTree(ctx context.Context, organizationID, userID string) (tagCore.Summaries, error)
}

// TagWriteDB creates and assigns tags.
type TagWriteDB interface {
	// InsertTag should store a new tag.
	InsertTag(ctx context.Context, t tagCore.Tag) error

	// AssignBranchTag should make a branch carry a tag.
	AssignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) error

	// UnassignBranchTag should make a branch stop carrying a tag.
	UnassignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) error
}

// Editor changes live documents through the realtime service.
//
//go:generate ../../../../../scripts/codegen/mock -t internal Editor editor
type Editor interface {
	// Flush should have the realtime service store what the editors of
	// the branch hold.
	Flush(ctx context.Context, documentID, branchID xid.ID) error

	// Apply should apply the operations to the branch in one batch.
	Apply(ctx context.Context, documentID, branchID xid.ID, ops []edit.Operation, userID string, system bool) (edit.Result, error)
}

// TreeNotifier tells connected clients that the document tree changed.
//
//go:generate ../../../../../scripts/codegen/mock -t internal TreeNotifier tree_notifier
type TreeNotifier interface {
	// NotifyTreeChange should tell subscribers that the tree under
	// parentID changed.
	NotifyTreeChange(organizationID string, parentID null.Value[xid.ID])
}

// TagNotifier tells connected clients that tags changed.
//
//go:generate ../../../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree changed.
	NotifyTreeChange(organizationID string)

	// NotifyBranchTagsChange should tell subscribers that a branch's
	// tags changed.
	NotifyBranchTagsChange(organizationID string, documentID, branchID xid.ID)
}
