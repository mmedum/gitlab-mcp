package service

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mmedum/gitlab-mcp/v4/internal/gapi"
	"github.com/mmedum/gitlab-mcp/v4/internal/gitlab"
	"github.com/mmedum/gitlab-mcp/v4/internal/model"
	"github.com/mmedum/gitlab-mcp/v4/internal/render"
)

// maxDiffPages bounds the file diffs read for one commit.
const maxDiffPages = 3

// GetFile reads a file at a ref. Text is shown inside a boundary
// under the budget; binary content is described, never shown.
func (s *Service) GetFile(ctx context.Context, raw, path, ref string, offset int) (model.File, error) {
	p, pref, err := s.project(ctx, raw)
	if err != nil {
		return model.File{}, err
	}
	path = strings.Trim(path, "/")
	if path == "" {
		return model.File{}, gapi.Errf(gapi.ClassInvalid, "path is empty: pass a file path relative to the repository root")
	}
	f, err := s.client.GetFile(ctx, p, path, ref)
	if err != nil {
		return model.File{}, err
	}
	content := []byte(f.Content)
	if f.Encoding == "base64" {
		if content, err = base64.StdEncoding.DecodeString(f.Content); err != nil {
			return model.File{}, gapi.Errf(gapi.ClassUnexpected, "GitLab's file content was not valid base64")
		}
	}
	out := model.File{Project: pref, Path: f.FilePath, Ref: f.Ref, Size: f.Size, BlobID: f.BlobID,
		LastCommitID: f.LastCommitID, CommitID: f.CommitID, SHA256: f.ContentSHA256, ContentType: render.ContentType(content)}
	if out.UntrustedContent, out.Binary, out.Budget, err = fileContent(content, offset); err != nil {
		return model.File{}, err
	}
	return out, nil
}

// fileContent is a file's text from offset under the file budget, with
// hidden characters made visible, or, for binary content, nothing and a
// flag that says why.
func fileContent(content []byte, offset int) (string, bool, model.Budget, error) {
	if render.IsBinary(content) {
		return "", true, model.Budget{BudgetChars: render.FileBudget}, nil
	}
	text, visible := render.Code(string(content))
	shown, budget, err := cut(text, visible, offset, render.FileBudget, "the file", "offset")
	return shown, false, budget, err
}

// ListTree lists a directory.
func (s *Service) ListTree(ctx context.Context, raw string, q gapi.TreeQuery, opts gapi.ListOptions) (model.Tree, error) {
	p, ref, err := s.project(ctx, raw)
	if err != nil {
		return model.Tree{}, err
	}
	q.Path = strings.Trim(q.Path, "/")
	rows, page, err := s.client.ListTree(ctx, p, q, opts)
	if err != nil {
		return model.Tree{}, err
	}
	out := model.Tree{Project: ref, Ref: q.Ref, Path: q.Path, Entries: make([]model.TreeEntry, 0, len(rows)),
		Listing: listing(len(rows), page)}
	for _, e := range rows {
		out.Entries = append(out.Entries, model.TreeEntry{Path: e.Path, Type: e.Type, Mode: e.Mode, ID: e.ID})
	}
	return out, nil
}

// ListBranches lists branches.
func (s *Service) ListBranches(ctx context.Context, raw, search string, opts gapi.ListOptions) (model.Branches, error) {
	p, ref, err := s.project(ctx, raw)
	if err != nil {
		return model.Branches{}, err
	}
	rows, page, err := s.client.ListBranches(ctx, p, search, opts)
	if err != nil {
		return model.Branches{}, err
	}
	out := model.Branches{Project: ref, Branches: make([]model.Branch, 0, len(rows)), Listing: listing(len(rows), page)}
	for _, b := range rows {
		title, _ := render.Line(b.Commit.Title, render.TitleChars)
		out.Branches = append(out.Branches, model.Branch{Name: b.Name, Default: b.Default, Protected: b.Protected,
			Merged: b.Merged, CanPush: b.CanPush, CommitID: b.Commit.ID, CommittedAt: b.Commit.CommittedDate,
			UntrustedCommitTitle: title})
	}
	return out, nil
}

// ListProtectedBranches lists a project's protected-branch rules, with
// who may push, merge and unprotect under each.
func (s *Service) ListProtectedBranches(ctx context.Context, raw string, opts gapi.ListOptions) (model.ProtectedBranches, error) {
	p, ref, err := s.project(ctx, raw)
	if err != nil {
		return model.ProtectedBranches{}, err
	}
	rows, page, err := s.client.ListProtectedBranches(ctx, p, opts)
	if err != nil {
		return model.ProtectedBranches{}, err
	}
	out := model.ProtectedBranches{Project: ref, Rules: make([]model.ProtectedBranch, 0, len(rows)), Listing: listing(len(rows), page)}
	for _, r := range rows {
		out.Rules = append(out.Rules, protectedBranchRow(r))
	}
	return out, nil
}

func protectedBranchRow(r gitlab.ProtectedBranch) model.ProtectedBranch {
	return model.ProtectedBranch{ID: r.ID, Name: r.Name, Wildcard: strings.Contains(r.Name, "*"),
		AllowedToPush: accessRules(r.PushAccessLevels), AllowedToMerge: accessRules(r.MergeAccessLevels),
		AllowedToUnprotect: accessRules(r.UnprotectAccessLevels), AllowForcePush: r.AllowForcePush,
		CodeOwnerApprovalRequired: r.CodeOwnerApprovalRequired, Inherited: r.Inherited, Version: protectedBranchVersion(r)}
}

// protectedBranchVersion is the witness for a change of a rule: a hash of
// the rule. A rule exposes no timestamp or version, in CE or EE
// (lib/api/entities/protected_branch.rb, v19.5.6-ee).
func protectedBranchVersion(r gitlab.ProtectedBranch) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%t\x00%s", r.Name, r.AllowForcePush, optional(r.CodeOwnerApprovalRequired))
	for _, list := range [][]gitlab.AccessLevel{r.PushAccessLevels, r.MergeAccessLevels, r.UnprotectAccessLevels} {
		b.WriteString("\x00" + entriesKey(list))
	}
	return contentHash(b.String())
}

// entriesKey spells out a rule's entries, ids included and in id order,
// so two reads compare equal only when no entry was added, removed or
// changed, whatever order GitLab returned them in.
func entriesKey(list []gitlab.AccessLevel) string {
	var b strings.Builder
	for _, a := range slices.SortedFunc(slices.Values(list), func(x, y gitlab.AccessLevel) int { return cmp.Compare(x.ID, y.ID) }) {
		fmt.Fprintf(&b, "%d:%s:%s:%s:%s;", a.ID, optional(a.AccessLevel), optional(a.UserID), optional(a.GroupID), optional(a.DeployKeyID))
	}
	return b.String()
}

// optional prints a pointer's value, or nothing for nil.
func optional[T any](v *T) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

// accessRules reads the entries of a protection rule, or of a group's
// default protection.
func accessRules(rows []gitlab.AccessLevel) []model.AccessRule {
	out := make([]model.AccessRule, 0, len(rows))
	for _, a := range rows {
		out = append(out, accessRule(a))
	}
	return out
}

// accessRule reads one entry of a protection rule. A role is named only
// at a level GitLab allows there: 0 is no one, and 30, 40 and 60 take
// the names list_members gives them.
func accessRule(a gitlab.AccessLevel) model.AccessRule {
	out := model.AccessRule{UserID: a.UserID, GroupID: a.GroupID, DeployKeyID: a.DeployKeyID}
	switch {
	case a.UserID != nil:
		out.Kind = "user"
	case a.GroupID != nil:
		out.Kind = "group"
	case a.DeployKeyID != nil:
		out.Kind = "deploy_key"
	default:
		out.Kind = "role"
		out.AccessLevel = a.AccessLevel
		if a.AccessLevel == nil {
			break
		}
		switch level := *a.AccessLevel; level {
		case 0:
			name := "no one"
			out.Role = &name
		case 30, 40, 60:
			name := roles[level]
			out.Role = &name
		}
	}
	return out
}

// ListCommits lists commits reachable from a ref.
func (s *Service) ListCommits(ctx context.Context, raw string, q gapi.CommitQuery, opts gapi.ListOptions) (model.Commits, error) {
	p, ref, err := s.project(ctx, raw)
	if err != nil {
		return model.Commits{}, err
	}
	rows, page, err := s.client.ListCommits(ctx, p, q, opts)
	if err != nil {
		return model.Commits{}, err
	}
	out := model.Commits{Project: ref, Ref: q.Ref, Commits: make([]model.CommitRow, 0, len(rows)), Listing: listing(len(rows), page)}
	for _, c := range rows {
		out.Commits = append(out.Commits, commitRow(c))
	}
	return out, nil
}

// commitRow is a commit as a listing shows it.
func commitRow(c gitlab.Commit) model.CommitRow {
	title, _ := render.Line(c.Title, render.TitleChars)
	return model.CommitRow{ID: c.ID, ShortID: c.ShortID, AuthorName: c.AuthorName, AuthoredAt: c.AuthoredDate,
		CommittedAt: c.CommittedDate, Parents: len(c.ParentIDs), UntrustedTitle: title}
}

// GetCommit reads a commit and its diffs under the budget, starting at
// the fileOffset-th changed file. A diff that does not fit is named, and
// file_offset continues from it. The message is shown from
// messageOffset, and a cut one says where to continue. The merge
// requests that contain the commit are read with the diffs, best
// effort, and only on a first read: a read that continues from any
// offset leaves them out.
func (s *Service) GetCommit(ctx context.Context, raw, sha string, fileOffset, diffOffset, messageOffset int) (model.Commit, error) {
	p, ref, err := s.project(ctx, raw)
	if err != nil {
		return model.Commit{}, err
	}
	var (
		wg       sync.WaitGroup
		c        *gitlab.Commit
		diffs    []gitlab.Diff
		complete bool
		mrs      *model.LinkedItems
		mrsErr   error
	)
	if c, err = s.client.GetCommit(ctx, p, sha); err != nil {
		return model.Commit{}, err
	}
	// Both read the commit just read, by its id, so a branch that moves
	// in between cannot mix two commits.
	wg.Go(func() { diffs, complete, err = s.commitDiffs(ctx, p, c.ID) })
	if fileOffset == 0 && diffOffset == 0 && messageOffset == 0 {
		wg.Go(func() {
			mrs, mrsErr = linked(func(opts gapi.ListOptions) ([]gitlab.LinkedMergeRequest, gapi.Page, error) {
				return s.client.ListCommitMergeRequests(ctx, p, c.ID, opts)
			}, linkedMergeRequest)
		})
	}
	wg.Wait()
	if err != nil {
		return model.Commit{}, err
	}
	if mrsErr != nil {
		return model.Commit{}, mrsErr
	}
	d, err := budgetDiffs(diffs, complete, fileOffset, diffOffset)
	if err != nil {
		return model.Commit{}, err
	}
	msg, hiddenMsg := render.Code(c.Message)
	msg, msgBudget, err := cut(msg, hiddenMsg, messageOffset, render.CommitMessageBudget, "the message", "message_offset")
	if err != nil {
		return model.Commit{}, err
	}
	// The message's hidden characters are counted in its budget, and the
	// diffs' in HiddenRemoved: each once.
	out := model.Commit{Project: ref, ID: c.ID, ShortID: c.ShortID, WebURL: c.WebURL, AuthorName: c.AuthorName,
		AuthoredAt: c.AuthoredDate, CommitterName: c.CommitterName, CommittedAt: c.CommittedDate,
		ParentIDs: nonNil(c.ParentIDs), UntrustedMessage: msg, MessageBudget: msgBudget, Files: d.Files,
		NotShown: d.NotShown, FilesComplete: d.FilesComplete, NextFileOffset: d.NextFileOffset, DiffBudget: d.DiffBudget,
		HiddenRemoved: d.HiddenRemoved, FileOffset: fileOffset, MergeRequests: mrs}
	if c.Stats != nil {
		out.Additions, out.Deletions = c.Stats.Additions, c.Stats.Deletions
	}
	return out, nil
}

// budgetDiffs shows the diffs from the fileOffset-th under the diff
// budget. A diff that does not fit is named, and file_offset
// continues from it; a diff GitLab itself left out is named with GitLab's
// reason rather than shown as empty. complete says whether diffs is every
// changed file.
func budgetDiffs(diffs []gitlab.Diff, complete bool, fileOffset, diffOffset int) (model.Diffs, error) {
	if fileOffset > len(diffs) {
		return model.Diffs{}, gapi.Errf(gapi.ClassInvalid, "file_offset %d is past the %d changed files read", fileOffset, len(diffs))
	}
	if diffOffset < 0 || (diffOffset > 0 && fileOffset == len(diffs)) {
		return model.Diffs{}, gapi.Errf(gapi.ClassInvalid, "diff_offset continues the diff of the file at file_offset: "+
			"pass both as a truncated result gave them")
	}
	out := model.Diffs{Files: []model.FileDiff{}, NotShown: []model.FileChange{}, FilesComplete: complete,
		DiffBudget: render.DiffBudget}
	used := 0
	for i, d := range diffs[fileOffset:] {
		status := diffStatus(d)
		change := model.FileChange{OldPath: d.OldPath, NewPath: d.NewPath, Status: status}
		if i == 0 && diffOffset > 0 && (d.TooLarge || d.Collapsed) {
			return model.Diffs{}, gapi.Errf(gapi.ClassInvalid, "the file at file_offset %d has no diff to continue: GitLab left it out", fileOffset)
		}
		switch {
		case d.TooLarge:
			change.Reason = "too_large"
			out.NotShown = append(out.NotShown, change)
			continue
		case d.Collapsed:
			change.Reason = "collapsed"
			out.NotShown = append(out.NotShown, change)
			continue
		}
		// Once the budget is spent, the rest are named without preparing
		// their text.
		if out.NextFileOffset != nil {
			change.Reason = "budget"
			out.NotShown = append(out.NotShown, change)
			continue
		}
		text, visible := render.Code(d.Diff)
		fd := model.FileDiff{OldPath: d.OldPath, NewPath: d.NewPath, Status: status}
		if i == 0 && diffOffset > 0 {
			// A diff continued: from where the last result cut it.
			total := utf8.RuneCountInString(text)
			if diffOffset > total {
				return model.Diffs{}, gapi.Errf(gapi.ClassInvalid, "diff_offset %d is past the end of this file's diff, which has %d characters",
					diffOffset, total)
			}
			text, _ = render.Cut(text, diffOffset, total)
			fd.DiffOffset = diffOffset
		}
		size := utf8.RuneCountInString(text)
		if used+size > render.DiffBudget && len(out.Files) > 0 {
			next := fileOffset + i
			out.NextFileOffset = &next
			change.Reason = "budget"
			out.NotShown = append(out.NotShown, change)
			continue
		}
		if size > render.DiffBudget {
			// The first diff alone is over the budget: it is cut, and
			// diff_offset reads on from the cut.
			var b model.Budget
			text, b = render.Cut(text, 0, render.DiffBudget)
			fd.Truncated = true
			if b.ContinueOffset != nil {
				next := fd.DiffOffset + *b.ContinueOffset
				fd.ContinueDiffOffset = &next
			}
		}
		fd.UntrustedDiff = text
		if fd.DiffOffset > 0 || fd.Truncated {
			// Only part is shown: count what render.Code marked in it.
			visible = strings.Count(text, "<U+")
		}
		out.HiddenRemoved += visible
		used += size
		out.Files = append(out.Files, fd)
	}
	return out, nil
}

// commitDiffs reads a commit's per-file diffs, up to maxDiffPages.
func (s *Service) commitDiffs(ctx context.Context, p gapi.Project, sha string) ([]gitlab.Diff, bool, error) {
	return readPages(maxDiffPages, func(opts gapi.ListOptions) ([]gitlab.Diff, gapi.Page, error) {
		return s.client.GetCommitDiff(ctx, p, sha, opts)
	})
}

func diffStatus(d gitlab.Diff) string {
	switch {
	case d.NewFile:
		return "added"
	case d.DeletedFile:
		return "deleted"
	case d.RenamedFile:
		return "renamed"
	}
	return "modified"
}
