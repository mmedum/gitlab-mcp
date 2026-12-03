package gitlabtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// POST /projects makes a project in a group, following
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.5.6-ee/app/services/projects/create_service.rb,
// as the live steps on create_project check: a visibility
// wider than the group's is lowered to the group's without an error, the
// default branch is the one given only with a first commit, and only
// initialize_with_readme makes a first commit.

// createProject answers POST /projects for a group the account may
// create projects in: a developer or above, as project_creation_level
// developer allows.
func (s *Server) createProject(w http.ResponseWriter, r *http.Request, user string) {
	var in struct {
		Name                 string `json:"name"`
		Path                 string `json:"path"`
		NamespaceID          int64  `json:"namespace_id"`
		Visibility           string `json:"visibility"`
		Description          string `json:"description"`
		InitializeWithReadme bool   `json:"initialize_with_readme"`
		DefaultBranch        string `json:"default_branch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		message(w, http.StatusBadRequest, "400 Bad request - body is not JSON")
		return
	}
	g := s.findGroup(strconv.FormatInt(in.NamespaceID, 10))
	switch {
	case g == nil || !s.groupReadable(g.id, user):
		message(w, http.StatusNotFound, "404 Namespace Not Found")
		return
	case s.groupLevel(g.id, user) < 30:
		message(w, http.StatusForbidden, "403 Forbidden")
		return
	}
	full := g.path + "/" + in.Path
	if s.findGroup(full) != nil || slices.ContainsFunc(s.projects, func(p *project) bool { return strings.EqualFold(p.PathWithNamespace, full) }) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": map[string]any{"path": []string{"has already been taken"}}})
		return
	}
	vis := in.Visibility
	if g.private || vis == "" {
		vis = "private"
	}
	p := s.newProject(g.path, in.Path, in.Name, vis, g.id, user)
	p.Description = in.Description
	// An empty project reports the instance's default, whatever
	// default_branch says.
	p.DefaultBranch = "main"
	if in.InitializeWithReadme && in.DefaultBranch != "" {
		p.DefaultBranch = in.DefaultBranch
	}
	p.EmptyRepo = !in.InitializeWithReadme
	if in.InitializeWithReadme {
		s.addCommits(p, p.DefaultBranch, 1, map[string]string{"README.md": "# " + in.Name + "\n"})
		s.addBranch(p, p.DefaultBranch, true, true)
	}
	writeJSON(w, http.StatusCreated, s.projectJSON(p))
}

// groupLevel is the account's highest role in a group or a group above
// it, 0 for none.
func (s *Server) groupLevel(id int64, user string) int {
	best := 0
	for a := id; a != 0; a = s.parentOf(a) {
		best = max(best, s.groupLevels[a][user])
	}
	return best
}

// SetGroupLevel makes the account a member of a group at a role. It
// reports whether the group exists.
func (s *Server) SetGroupLevel(groupPath, user string, level int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.findGroup(groupPath)
	if g == nil {
		return false
	}
	if s.groupLevels[g.id] == nil {
		s.groupLevels[g.id] = map[string]int{}
	}
	s.groupLevels[g.id][user] = level
	return true
}
