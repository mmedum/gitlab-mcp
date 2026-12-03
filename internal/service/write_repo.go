package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mmedum/gitlab-mcp/v4/internal/config"
	"github.com/mmedum/gitlab-mcp/v4/internal/gapi"
	"github.com/mmedum/gitlab-mcp/v4/internal/gitlab"
	"github.com/mmedum/gitlab-mcp/v4/internal/model"
)

// Branches, commits and to-do items.

// CreateBranch creates a branch at ref, the default branch when ref is
// empty. A name a protected rule covers is refused as create_commit
// refuses it: a new protected branch at a ref of the caller's choosing
// would put code there that no merge request showed.
func (s *Service) CreateBranch(ctx context.Context, raw, branch, ref string) (model.BranchWrite, error) {
	if strings.TrimSpace(branch) == "" {
		return model.BranchWrite{}, gapi.Errf(gapi.ClassInvalid, "branch is empty")
	}
	t, err := s.writeTarget(ctx, raw)
	if err != nil {
		return model.BranchWrite{}, err
	}
	if ref == "" {
		ref = t.project.DefaultBranch
	}
	if err := s.guardBranch(ctx, t, branch, nil); err != nil {
		return model.BranchWrite{}, err
	}
	if gapi.IsDryRun(ctx) {
		return model.BranchWrite{Outcome: "dry_run", Branch: branch, Write: model.Write{DryRun: true, Target: t.ref,
			WouldSend: preview("POST", "create a branch", []string{"branch", "ref"})}}, nil
	}
	b, err := s.client.CreateBranch(ctx, t.p, branch, ref)
	if err != nil {
		return model.BranchWrite{}, settle(err, "branch", func() (string, error) {
			got, err := s.client.GetBranch(ctx, t.p, branch)
			if gapi.IsClass(err, gapi.ClassNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("the branch exists at %s", got.Commit.ID), nil
		})
	}
	return model.BranchWrite{Outcome: "created", Branch: b.Name, CommitSHA: b.Commit.ID, Protected: b.Protected, WebURL: b.WebURL,
		Write: model.Write{Target: t.ref}}, nil
}

// CommitAction is one file change of create_commit.
type CommitAction struct {
	Action       string // create, update, delete or move
	FilePath     string
	PreviousPath string
	Content      string
	Encoding     string // text or base64
	LastCommitID string
}

// CommitCreate is create_commit's request.
type CommitCreate struct {
	Project     string
	Branch      string
	StartBranch string
	Message     string
	Actions     []CommitAction
}

// MaxCommitActions caps one commit's file changes.
const MaxCommitActions = 100

func (in CommitCreate) check() error {
	switch {
	case strings.TrimSpace(in.Branch) == "":
		return gapi.Errf(gapi.ClassInvalid, "branch is empty")
	case strings.TrimSpace(in.Message) == "":
		return gapi.Errf(gapi.ClassInvalid, "message is empty")
	case len(in.Actions) == 0:
		return gapi.Errf(gapi.ClassInvalid, "actions is empty: a commit changes at least one file")
	case len(in.Actions) > MaxCommitActions:
		return gapi.Errf(gapi.ClassInvalid, "a commit takes at most %d actions", MaxCommitActions)
	}
	for i, a := range in.Actions {
		n := i + 1
		switch {
		case strings.TrimSpace(a.FilePath) == "":
			return gapi.Errf(gapi.ClassInvalid, "action %d has no file_path", n)
		case a.Action != "create" && a.Action != "update" && a.Action != "delete" && a.Action != "move":
			return gapi.Errf(gapi.ClassInvalid, "action %d: action must be create, update, delete or move", n)
		case a.Action != "create" && a.LastCommitID == "":
			// The witness: GitLab refuses the change when the file
			// moved on since this commit id.
			return gapi.Errf(gapi.ClassInvalid, "action %d (%s) needs the file's last_commit_id, as get_file returned it, so a change "+
				"made since is not overwritten", n, a.Action)
		case a.Action == "move" && a.PreviousPath == "":
			return gapi.Errf(gapi.ClassInvalid, "action %d (move) needs previous_path, the file's path before the move", n)
		case a.Encoding != "" && a.Encoding != "text" && a.Encoding != "base64":
			return gapi.Errf(gapi.ClassInvalid, "action %d: encoding must be text or base64", n)
		}
	}
	return nil
}

// CreateCommit commits file changes to a branch. It refuses the default
// branch and every protected branch, read at call time: code reaches a
// protected branch only through a merge request.
func (s *Service) CreateCommit(ctx context.Context, in CommitCreate) (model.CommitWrite, error) {
	if err := in.check(); err != nil {
		return model.CommitWrite{}, err
	}
	t, err := s.writeTarget(ctx, in.Project)
	if err != nil {
		return model.CommitWrite{}, err
	}
	before, err := s.client.GetBranch(ctx, t.p, in.Branch)
	exists := err == nil
	if err != nil && !gapi.IsClass(err, gapi.ClassNotFound) {
		return model.CommitWrite{}, err
	}
	if !exists {
		before = nil
	}
	if err := s.guardBranch(ctx, t, in.Branch, before); err != nil {
		return model.CommitWrite{}, err
	}
	switch {
	case !exists && in.StartBranch == "":
		return model.CommitWrite{}, gapi.Errf(gapi.ClassInvalid, "the branch does not exist: pass start_branch to create it from another "+
			"branch, such as %s", t.project.DefaultBranch)
	case exists && in.StartBranch != "":
		return model.CommitWrite{}, gapi.Errf(gapi.ClassInvalid, "the branch already exists, and start_branch only names where a new one "+
			"starts: leave start_branch out to commit on top of it")
	}
	body := gapi.CommitCreate{Branch: in.Branch, StartBranch: in.StartBranch, CommitMessage: in.Message}
	files := make([]string, 0, len(in.Actions))
	for _, a := range in.Actions {
		action := gapi.CommitAction{Action: a.Action, FilePath: a.FilePath, PreviousPath: a.PreviousPath, Encoding: a.Encoding,
			LastCommitID: a.LastCommitID}
		switch {
		case a.Action == "create" || a.Action == "update":
			action.Content = &a.Content
		case a.Action == "move" && a.Content != "":
			// A move keeps the file's own content only when content is left
			// out, as the API docs say: an empty one empties the moved file.
			// Checked by the live steps "a commit changes, moves and deletes
			// files" and "a moved file is read at its new path".
			// https://docs.gitlab.com/api/commits/
			action.Content = &a.Content
		}
		body.Actions = append(body.Actions, action)
		files = append(files, a.FilePath)
	}
	if gapi.IsDryRun(ctx) {
		return model.CommitWrite{Outcome: "dry_run", Branch: in.Branch, Files: files, ParentIDs: []string{}, Write: model.Write{DryRun: true,
			Target: t.ref, WouldSend: preview("POST", "commit to a branch", fieldsOf(body))}}, nil
	}
	c, err := s.client.CreateCommit(ctx, t.p, body)
	if err != nil {
		return model.CommitWrite{}, settle(err, "commit", func() (string, error) {
			return s.findCommit(ctx, t.p, in.Branch, in.Message, before, exists)
		})
	}
	out := model.CommitWrite{Outcome: "created", SHA: c.ID, ShortID: c.ShortID, Branch: in.Branch, ParentIDs: nonNil(c.ParentIDs),
		Files: files, WebURL: c.WebURL, Write: model.Write{Target: t.ref}}
	if c.Stats != nil {
		out.Additions, out.Deletions = c.Stats.Additions, c.Stats.Deletions
	}
	head, err := s.client.GetBranch(ctx, t.p, in.Branch)
	if err != nil {
		out.Notes = append(out.Notes, "The commit was made; reading the branch afterwards failed, so its head is not reported.")
		return out, nil //nolint:nilerr // the commit exists; a failed read afterwards is said, not a failed call
	}
	out.BranchHead = head.Commit.ID
	if head.Commit.ID != c.ID {
		out.Notes = append(out.Notes, "The branch has moved past this commit already: someone pushed after it.")
	}
	return out, nil
}

// findCommit settles an ambiguous commit: the branch's head moved, to a
// commit with this message.
func (s *Service) findCommit(ctx context.Context, p gapi.Project, branch, message string, before *gitlab.Branch, existed bool) (string, error) {
	head, err := s.client.GetBranch(ctx, p, branch)
	if gapi.IsClass(err, gapi.ClassNotFound) && !existed {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if existed && head.Commit.ID == before.Commit.ID {
		return "", nil
	}
	if sameText(head.Commit.Message, message) {
		return fmt.Sprintf("commit %s, the branch's head", head.Commit.ID), nil
	}
	return "", fmt.Errorf("the branch moved to a commit with another message")
}

// maxProtectedPages bounds the protected-branch rules read for the guard:
// a thousand rules, far past any project's.
const maxProtectedPages = 10

// guardBranch refuses the default branch and any protected branch (D-33).
// A branch that exists says itself whether a rule protects it, as
// GitLab matched it, wildcard rules included; one the commit would
// create is held to the rules, read at call time, since it would be
// protected once made. Checked by the live steps "a commit to a branch a
// wildcard rule protects is refused" and "a commit starting a branch a
// wildcard rule would protect is refused".
// https://docs.gitlab.com/api/branches/
func (s *Service) guardBranch(ctx context.Context, t target, branch string, existing *gitlab.Branch) error {
	if branch == t.project.DefaultBranch {
		return gapi.Errf(gapi.ClassBlocked, "the default branch takes code only through a merge request, so this server does not commit to it; "+
			"nothing was sent. Commit to a new branch (start_branch %s), then open a merge request with create_merge_request", branch)
	}
	const refusal = "a protected branch takes code only through a merge request; nothing was sent. " +
		"Commit to a new branch, then open a merge request with create_merge_request"
	if existing != nil {
		if existing.Protected {
			return gapi.Errf(gapi.ClassBlocked, "the branch is protected, and %s", refusal)
		}
		return nil
	}
	rule, err := protectingRule(func(o gapi.ListOptions) ([]string, gapi.Page, error) {
		rows, page, err := s.client.ListProtectedBranches(ctx, t.p, o)
		return ruleNames(rows, func(r gitlab.ProtectedBranch) string { return r.Name }), page, err
	}, "branch", branch)
	if err != nil {
		return err
	}
	if rule != "" {
		return gapi.Errf(gapi.ClassBlocked, "the branch would be protected (rule %q) once created, and %s", rule, refusal)
	}
	return nil
}

// protectingRule reads a project's protection rules for a kind of ref,
// branch or tag, and names the one that covers name, or "" for none. A
// project with more rules than one read covers is refused, since a rule
// past them could cover it.
func protectingRule(read func(gapi.ListOptions) ([]string, gapi.Page, error), kind, name string) (string, error) {
	rules, complete, err := readPages(maxProtectedPages, read)
	if err != nil {
		return "", err
	}
	if !complete {
		return "", gapi.Errf(gapi.ClassBlocked, "the project has more protected-%s rules than one read covers (%d), so whether this "+
			"%s would be protected cannot be told; nothing was sent", kind, len(rules), kind)
	}
	for _, r := range rules {
		if protectedMatch(r, name) {
			return r, nil
		}
	}
	return "", nil
}

// ruleNames is the names of a page of protection rules.
func ruleNames[T any](rows []T, name func(T) string) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, name(r))
	}
	return out
}

// protectedMatch applies a protected-branch rule: an exact name, or a
// pattern whose * matches any characters, slashes included, as GitLab's
// RefMatcher does.
func protectedMatch(rule, branch string) bool {
	parts := strings.Split(rule, "*")
	if len(parts) == 1 {
		return rule == branch
	}
	rest, ok := strings.CutPrefix(branch, parts[0])
	if !ok {
		return false
	}
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return len(rest) >= len(last) && strings.HasSuffix(rest, last)
}

// MaxTodos caps mark_todos_done.
const MaxTodos = 100

// MarkTodosDone marks the signed-in account's to-do items done by id.
// Under GITLAB_MCP_WRITE_NAMESPACES an item whose project is outside it
// is refused like any other write; the items' projects are read
// once for that, and only then.
func (s *Service) MarkTodosDone(ctx context.Context, ids []int64) (model.TodosDone, error) {
	if _, err := s.api(); err != nil {
		return model.TodosDone{}, err
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	switch {
	case len(ids) == 0:
		return model.TodosDone{}, gapi.Errf(gapi.ClassInvalid, "ids is empty; list_todos lists the ids")
	case len(ids) > MaxTodos:
		return model.TodosDone{}, gapi.Errf(gapi.ClassInvalid, "at most %d to-do items at a time", MaxTodos)
	case ids[0] <= 0:
		return model.TodosDone{}, gapi.Errf(gapi.ClassInvalid, "a to-do item id is a positive number")
	}
	out := model.TodosDone{Outcome: "none_done", Items: make([]model.TodoDone, 0, len(ids))}
	refused, err := s.todosOutside(ctx, ids)
	if err != nil {
		return model.TodosDone{}, err
	}
	if gapi.IsDryRun(ctx) {
		for _, id := range ids {
			item := model.TodoDone{ID: id, Outcome: "would_mark"}
			if why := refused[id]; why != "" {
				item = model.TodoDone{ID: id, Outcome: "blocked", Error: why}
			}
			out.Items = append(out.Items, item)
		}
		out.Outcome, out.DryRun = "dry_run", true
		out.WouldSend = preview("POST", fmt.Sprintf("mark %d to-do item(s) done", len(ids)), nil)
		return out, nil
	}
	// Each item answers for itself, so they are marked at once; the
	// client's concurrency bound paces them.
	items := make([]model.TodoDone, len(ids))
	marks := make([]func() error, len(ids))
	for i, id := range ids {
		marks[i] = func() error {
			if why := refused[id]; why != "" {
				items[i] = model.TodoDone{ID: id, Outcome: "blocked", Error: why}
				return nil
			}
			t, err := s.client.MarkTodoDone(ctx, id)
			switch {
			case gapi.IsClass(err, gapi.ClassNotFound):
				items[i] = model.TodoDone{ID: id, Outcome: "not_found", Error: "no such to-do item of yours"}
			case err != nil:
				items[i] = model.TodoDone{ID: id, Outcome: "failed", Error: gapi.AsError(err).Error()}
			case t.State != "done":
				items[i] = model.TodoDone{ID: id, Outcome: "failed", Error: "GitLab answered with the item still " + t.State}
			default:
				items[i] = model.TodoDone{ID: id, Outcome: "done"}
			}
			return nil
		}
	}
	_ = parallel(marks...) // every mark reports into items
	out.Items = items
	done := 0
	for _, it := range items {
		if it.Outcome == "done" {
			done++
		}
	}
	if done == len(ids) {
		out.Outcome = "done"
	} else if done > 0 {
		out.Outcome = "partly_done"
	}
	return out, nil
}

// maxTodoPages bounds the read that finds the projects of to-do items.
const maxTodoPages = 10

// todosOutside names, per id, why an item may not be marked under the
// write allow-list: its project is outside it, or it was not among the
// pending items read, so its project could not be told. An item already
// done is not pending, and marking it again changes nothing, so it is
// let through. Without the allow-list nothing is read.
func (s *Service) todosOutside(ctx context.Context, ids []int64) (map[int64]string, error) {
	if len(s.cfg.WriteNamespaces) == 0 {
		return nil, nil
	}
	pending, complete, err := readPages(maxTodoPages, func(o gapi.ListOptions) ([]gitlab.Todo, gapi.Page, error) {
		return s.client.ListTodos(ctx, gapi.TodoQuery{State: "pending"}, o)
	})
	if err != nil {
		return nil, err
	}
	out := map[int64]string{}
	for _, id := range ids {
		i := slices.IndexFunc(pending, func(t gitlab.Todo) bool { return t.ID == id })
		switch {
		case i < 0 && !complete:
			out[id] = "not among the pending items read, so whether its project is inside " + config.EnvWriteNamespaces + " could not be told"
		case i >= 0 && (pending[i].Project == nil || !s.writeAllowed(pending[i].Project.PathWithNamespace)):
			out[id] = "its project is outside " + config.EnvWriteNamespaces
		}
	}
	return out, nil
}

// ------------------------------------------------------ protected branches

// ProtectedBranchRequest is update_protected_branch's request. A nil
// level leaves that list as it is.
type ProtectedBranchRequest struct {
	Project string
	Name    string
	Version string
	Push    *int
	Merge   *int
}

// UpdateProtectedBranch sets who may push to and merge into the branches
// a rule covers, to no one (0) or maintainers (40) only (D-106). It never
// unprotects a branch or allows a force push, so the rule still covers
// the same branches and this server still commits to none of them.
func (s *Service) UpdateProtectedBranch(ctx context.Context, in ProtectedBranchRequest) (model.ProtectedBranchWrite, error) {
	switch {
	case strings.TrimSpace(in.Name) == "":
		return model.ProtectedBranchWrite{}, gapi.Errf(gapi.ClassInvalid, "name is empty: the rule's name as list_protected_branches returned it")
	case strings.TrimSpace(in.Version) == "":
		return model.ProtectedBranchWrite{}, gapi.Errf(gapi.ClassInvalid, "version is required: the rule's version as list_protected_branches returned it")
	case in.Push == nil && in.Merge == nil:
		return model.ProtectedBranchWrite{}, gapi.Errf(gapi.ClassInvalid, "give push_access_level, merge_access_level or both")
	}
	for _, l := range []struct {
		name  string
		level *int
	}{{"push_access_level", in.Push}, {"merge_access_level", in.Merge}} {
		if l.level != nil && *l.level != 0 && *l.level != 40 {
			return model.ProtectedBranchWrite{}, gapi.Errf(gapi.ClassInvalid, "%s is %d; this server sets 0 (no one) or 40 "+
				"(maintainers) only", l.name, *l.level)
		}
	}
	t, err := s.writeTarget(ctx, in.Project)
	if err != nil {
		return model.ProtectedBranchWrite{}, err
	}
	before, err := s.client.GetProtectedBranch(ctx, t.p, in.Name)
	if err != nil {
		return model.ProtectedBranchWrite{}, s.groupRule(ctx, t, in.Name, err)
	}
	row := protectedBranchRow(*before)
	if !strings.EqualFold(strings.TrimSpace(in.Version), row.Version) {
		return model.ProtectedBranchWrite{}, gapi.Errf(gapi.ClassStale, "the rule changed since it was read: its version is now %s. "+
			"Read it again with list_protected_branches, check the change still makes sense, and pass the new version", row.Version)
	}
	var body gapi.ProtectedBranchUpdate
	if body.AllowedToPush, err = levelChanges("push", before.PushAccessLevels, in.Push); err != nil {
		return model.ProtectedBranchWrite{}, err
	}
	if body.AllowedToMerge, err = levelChanges("merge", before.MergeAccessLevels, in.Merge); err != nil {
		return model.ProtectedBranchWrite{}, err
	}
	out := model.ProtectedBranchWrite{Outcome: "updated", Write: model.Write{Target: t.ref}, Before: row, Rule: row, Changed: []string{}}
	fields := fieldsOf(body)
	switch {
	case len(fields) == 0:
		out.Outcome, out.Notes = "unchanged", []string{"The rule already has those levels; nothing was sent."}
		return out, nil
	case gapi.IsDryRun(ctx):
		out.Outcome, out.DryRun, out.WouldSend = "dry_run", true, preview("PATCH", "change the protected-branch rule", fields)
		return out, nil
	}
	after, err := s.client.UpdateProtectedBranch(ctx, t.p, before.Name, body)
	if err != nil {
		return model.ProtectedBranchWrite{}, s.settleLevels(ctx, t, err, before.Name, row.Version, in)
	}
	out.Rule = protectedBranchRow(*after)
	out.Changed = names(field{"allowed_to_push", entriesKey(after.PushAccessLevels) != entriesKey(before.PushAccessLevels)},
		field{"allowed_to_merge", entriesKey(after.MergeAccessLevels) != entriesKey(before.MergeAccessLevels)})
	if !holdsLevel(after.PushAccessLevels, in.Push) || !holdsLevel(after.MergeAccessLevels, in.Merge) {
		out.Notes = append(out.Notes, "GitLab answered without error, but the rule it returned does not hold the levels asked for; "+
			"list_protected_branches shows what it holds.")
	}
	return out, nil
}

// groupRule explains a rule the project's own rules lack. GitLab reads
// one rule from the project's own (find_by! on protected_branches), and
// lists them with its group's (all_protected_branches, at most 100), so a
// group's rule is listed but answers 404 by name
// (lib/api/protected_branches.rb and app/finders/protected_branches_finder.rb
// at v19.5.6-ee).
func (s *Service) groupRule(ctx context.Context, t target, name string, err error) error {
	if !gapi.IsClass(err, gapi.ClassNotFound) {
		return err
	}
	rows, _, listErr := s.client.ListProtectedBranches(ctx, t.p, gapi.ListOptions{PerPage: gapi.MaxPerPage})
	if listErr == nil && slices.ContainsFunc(rows, func(r gitlab.ProtectedBranch) bool { return r.Name == name }) {
		return gapi.Errf(gapi.ClassBlocked, "the rule %q is set on a group, for every project under it; this server changes "+
			"only a project's own rules, and nothing was sent", name)
	}
	return err
}

// levelChanges is the PATCH entries that leave a list holding one role
// entry at level: every other entry destroyed, and level added only when
// absent, because GitLab refuses a level the list already holds even
// beside that entry's destroy: a role's access_level is unique per rule
// (app/models/concerns/protected_ref_access.rb at v19.5.6-ee), checked
// by the live spike "how a protected-branch rule's levels change". A
// user, group or deploy-key entry is refused, since a role change would
// leave it allowed.
func levelChanges(what string, entries []gitlab.AccessLevel, level *int) ([]gapi.AccessChange, error) {
	if level == nil {
		return nil, nil
	}
	var out []gapi.AccessChange
	held := false
	for _, e := range entries {
		switch {
		case accessRule(e).Kind != "role":
			return nil, gapi.Errf(gapi.ClassBlocked, "who may %s includes a user, a group or a deploy key, which this server does not "+
				"change, and setting the role alone would leave them allowed; nothing was sent. Change the rule in GitLab", what)
		case e.AccessLevel != nil && *e.AccessLevel == *level && !held:
			held = true
		default:
			out = append(out, gapi.AccessChange{ID: e.ID, Destroy: true})
		}
	}
	if !held {
		out = append(out, gapi.AccessChange{AccessLevel: level})
	}
	return out, nil
}

// holdsLevel reports whether a list is one role entry at level; a nil
// level asks for nothing and always holds.
func holdsLevel(entries []gitlab.AccessLevel, level *int) bool {
	if level == nil {
		return true
	}
	return len(entries) == 1 && accessRule(entries[0]).Kind == "role" && entries[0].AccessLevel != nil && *entries[0].AccessLevel == *level
}

// settleLevels turns a PATCH's ambiguous failure into its verdict by
// reading the rule (D-34). Every other error comes back unchanged.
func (s *Service) settleLevels(ctx context.Context, t target, err error, name, version string, in ProtectedBranchRequest) error {
	if !gapi.IsClass(err, gapi.ClassAmbiguousOutcome) {
		return err
	}
	now, readErr := s.client.GetProtectedBranch(ctx, t.p, name)
	switch {
	case readErr != nil:
		return gapi.Wrap(gapi.ClassAmbiguousOutcome, err, "GitLab did not confirm the change of the rule, and reading it failed too, "+
			"so it is unknown: %s", settledUnknown)
	case holdsLevel(now.PushAccessLevels, in.Push) && holdsLevel(now.MergeAccessLevels, in.Merge):
		return gapi.Wrap(gapi.ClassAmbiguousOutcome, err, "GitLab did not confirm the change of the rule, but a read shows it holds "+
			"the levels asked for. %s", settledLanded)
	case protectedBranchVersion(*now) == version:
		return gapi.Wrap(gapi.ClassAmbiguousOutcome, err, "GitLab did not confirm the change of the rule, and a read shows it "+
			"unchanged. %s", settledNotLanded)
	}
	return gapi.Wrap(gapi.ClassAmbiguousOutcome, err, "GitLab did not confirm the change of the rule, and a read shows it "+
		"changed otherwise, so it is unknown: %s", settledUnknown)
}
