package gitlabtest

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/mmedum/gitlab-mcp/v4/internal/gitlab"
)

// One protected-branch rule, read and changed by its name. Answers
// follow lib/api/protected_branches.rb at v19.5.6-ee and the live spike
// "how a protected-branch rule's levels change": a PATCH takes the
// allowed_to_push and allowed_to_merge arrays, an entry with _destroy
// removes the entry of that id, and a level the rule already holds is
// refused 422 even beside that entry's destroy. A group's rule is listed
// but not found by name.

// serveProtectedBranch answers GET and PATCH protected_branches/:name;
// it reports whether it answered.
func (s *Server) serveProtectedBranch(w http.ResponseWriter, r *http.Request, p *project, user string, seg []string) bool {
	if !match(seg, "protected_branches", "*") || (r.Method != http.MethodGet && r.Method != http.MethodPatch) {
		return false
	}
	// One rule is found among the project's own, never a group's.
	i := slices.IndexFunc(p.protected, func(rule gitlab.ProtectedBranch) bool {
		return rule.Name == seg[1] && (rule.Inherited == nil || !*rule.Inherited)
	})
	switch {
	case i < 0:
		message(w, http.StatusNotFound, "404 Not found")
	case r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, p.protected[i])
	case s.accessLevel(p, user) < 40:
		message(w, http.StatusForbidden, "403 Forbidden")
	default:
		s.patchProtectedBranch(w, r, p, i)
	}
	return true
}

// accessEntry is one entry of a PATCH's access-level arrays.
type accessEntry struct {
	ID          int64 `json:"id"`
	AccessLevel *int  `json:"access_level"`
	Destroy     bool  `json:"_destroy"`
}

func (s *Server) patchProtectedBranch(w http.ResponseWriter, r *http.Request, p *project, i int) {
	var in struct {
		Push  []accessEntry `json:"allowed_to_push"`
		Merge []accessEntry `json:"allowed_to_merge"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		message(w, http.StatusBadRequest, "400 Bad request - body is not JSON")
		return
	}
	rule := p.protected[i]
	next := nextAccessID(p)
	var msg string
	rule.PushAccessLevels, msg = applyAccess(rule.PushAccessLevels, in.Push, "Push", &next)
	if msg == "" {
		rule.MergeAccessLevels, msg = applyAccess(rule.MergeAccessLevels, in.Merge, "Merge", &next)
	}
	if msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": map[string]any{"base": []string{msg}}})
		return
	}
	p.protected[i] = rule
	writeJSON(w, http.StatusOK, rule)
}

// applyAccess applies a PATCH's entries to a rule's list, or names why
// GitLab refuses them.
func applyAccess(list []gitlab.AccessLevel, changes []accessEntry, what string, next *int64) ([]gitlab.AccessLevel, string) {
	out := slices.Clone(list)
	for _, c := range changes {
		switch {
		case c.Destroy:
			j := slices.IndexFunc(out, func(a gitlab.AccessLevel) bool { return a.ID == c.ID })
			if j < 0 {
				return nil, what + " access levels: no entry with that id"
			}
			out = slices.Delete(out, j, j+1)
		case c.AccessLevel != nil:
			if slices.ContainsFunc(list, func(a gitlab.AccessLevel) bool { return a.AccessLevel != nil && *a.AccessLevel == *c.AccessLevel }) {
				return nil, what + " access levels access level has already been taken"
			}
			level := *c.AccessLevel
			out = append(out, gitlab.AccessLevel{ID: *next, AccessLevel: &level,
				AccessLevelDescription: map[int]string{0: "No one", 30: "Developers + Maintainers", 40: "Maintainers"}[level]})
			*next++
		}
	}
	return out, ""
}

// nextAccessID is one past the largest entry id of the project's rules.
func nextAccessID(p *project) int64 {
	var top int64
	for _, rule := range p.protected {
		for _, list := range [][]gitlab.AccessLevel{rule.PushAccessLevels, rule.MergeAccessLevels, rule.UnprotectAccessLevels} {
			for _, a := range list {
				top = max(top, a.ID)
			}
		}
	}
	return top + 1
}

// SetProtectedBranch replaces the project's rule of that name, or adds it.
func (s *Server) SetProtectedBranch(projectPath string, rule gitlab.ProtectedBranch) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projectByPath(projectPath)
	if p == nil {
		return false
	}
	if i := slices.IndexFunc(p.protected, func(r gitlab.ProtectedBranch) bool { return r.Name == rule.Name }); i >= 0 {
		p.protected[i] = rule
		return true
	}
	p.protected = append(p.protected, rule)
	return true
}
