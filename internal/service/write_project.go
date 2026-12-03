package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/mmedum/gitlab-mcp/v4/internal/config"
	"github.com/mmedum/gitlab-mcp/v4/internal/gapi"
	"github.com/mmedum/gitlab-mcp/v4/internal/model"
)

// ProjectRequest is create_project's request.
type ProjectRequest struct {
	Namespace            string
	Name                 string
	Path                 string
	Visibility           string
	Description          string
	InitializeWithReadme bool
	DefaultBranch        string
}

// projectPath is a project path segment GitLab accepts
// (Gitlab::PathRegex.project_path_format_regex at v19.5.6-ee, narrowed to
// start and end with a letter or digit).
var projectPath = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]*[A-Za-z0-9])?$`)

// CreateProject makes a private or internal project in a group inside
// GITLAB_MCP_WRITE_NAMESPACES (D-107). A visibility wider than the
// group's is refused before anything is sent: Projects::CreateService
// lowers it to the group's without an error
// (https://gitlab.com/gitlab-org/gitlab/-/blob/v19.5.6-ee/app/services/projects/create_service.rb),
// checked by the live step "a project wider than its private group is refused".
func (s *Service) CreateProject(ctx context.Context, in ProjectRequest) (model.ProjectCreate, error) {
	c, err := s.api()
	if err != nil {
		return model.ProjectCreate{}, err
	}
	vis := in.Visibility
	if vis == "" {
		vis = "private"
	}
	switch {
	case in.DefaultBranch != "" && !in.InitializeWithReadme:
		// GitLab reports its own default for an empty project whatever
		// default_branch says: the live step "an empty project is created
		// in the run's subgroup" sent trunk and read back main.
		return model.ProjectCreate{}, gapi.Errf(gapi.ClassInvalid, "default_branch needs initialize_with_readme: GitLab keeps it "+
			"only with a first commit. An empty project takes its default branch from the first push")
	case strings.TrimSpace(in.Name) == "":
		return model.ProjectCreate{}, gapi.Errf(gapi.ClassInvalid, "name is empty")
	case !projectPath.MatchString(in.Path) || strings.Contains(in.Path, ".."):
		return model.ProjectCreate{}, gapi.Errf(gapi.ClassInvalid, "path is the project's own path segment: letters, digits, _, - and ., "+
			"starting and ending with a letter or digit, without a slash; the group goes in namespace")
	}
	g, err := gapi.ParseGroup(in.Namespace)
	if err != nil {
		return model.ProjectCreate{}, err
	}
	grp, err := c.GetGroup(ctx, g)
	if err != nil {
		return model.ProjectCreate{}, err
	}
	full := grp.FullPath + "/" + in.Path
	if !s.writeAllowed(grp.FullPath) {
		return model.ProjectCreate{}, gapi.Errf(gapi.ClassBlocked, "writes are confined by %s, and this group is outside every namespace it names; "+
			"nothing was sent. To create a project here, add the group to that setting and restart the server", config.EnvWriteNamespaces)
	}
	if visibilityRank(vis) > visibilityRank(grp.Visibility) {
		return model.ProjectCreate{}, gapi.Errf(gapi.ClassBlocked, "the group is %s, and GitLab would lower the project's visibility from %s to %s "+
			"without saying so; nothing was sent. Pass a visibility no wider than the group's", grp.Visibility, vis, grp.Visibility)
	}
	body := gapi.ProjectCreate{Name: in.Name, Path: in.Path, NamespaceID: grp.ID, Visibility: vis, Description: in.Description,
		InitializeWithReadme: in.InitializeWithReadme, DefaultBranch: in.DefaultBranch}
	if gapi.IsDryRun(ctx) {
		return model.ProjectCreate{Outcome: "dry_run", Write: model.Write{DryRun: true, WouldSend: preview("POST", "create a project", fieldsOf(body))},
			Group: grp.FullPath, GroupVisibility: grp.Visibility, PathWithNamespace: full, Visibility: vis,
			DefaultBranch: in.DefaultBranch, EmptyRepo: !in.InitializeWithReadme}, nil
	}
	p, err := c.CreateProject(ctx, body)
	if err != nil {
		return model.ProjectCreate{}, settle(err, "project", func() (string, error) {
			at, err := gapi.ParseProject(full)
			if err != nil {
				return "", err
			}
			found, err := c.GetProject(ctx, at)
			switch {
			case gapi.IsClass(err, gapi.ClassNotFound):
				return "", nil
			case err != nil:
				return "", err
			}
			return fmt.Sprintf("project %s, %s", found.PathWithNamespace, found.WebURL), nil
		})
	}
	return model.ProjectCreate{Outcome: "created",
		Write: model.Write{Target: model.WriteTarget{Project: projectRef(ctx, p.ID, p.PathWithNamespace), Visibility: p.Visibility}},
		Group: grp.FullPath, GroupVisibility: grp.Visibility, ID: p.ID, PathWithNamespace: p.PathWithNamespace, WebURL: p.WebURL,
		SSHURLToRepo: p.SSHURLToRepo, HTTPURLToRepo: p.HTTPURLToRepo, Visibility: p.Visibility, DefaultBranch: p.DefaultBranch,
		EmptyRepo: p.EmptyRepo}, nil
}
