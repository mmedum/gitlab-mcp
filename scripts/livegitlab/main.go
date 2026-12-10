//go:build live

// Command livegitlab drives the built server over stdio against
// gitlab.com, which is the check no fake can make: that the tools behave
// against GitLab itself.
//
// It reads only what it wrote. It creates two private scratch projects
// named for the run under the group -namespace names, fills them with its
// own files, branches, issues, comments and merge requests, drives every
// tool and option against them, and deletes them at the end unless -keep
// is set. Group and instance-wide searches carry the run's own word, so
// what comes back is the run's. Creating and deleting the projects are
// the driver's own writes, made through the client with the profile's
// token: the server has neither, since both are administration.
//
// Every line goes through the one redacting printer (`gates transcript`
// refuses any other way out). Hosts, paths, the account and the ids the
// run learns are masked; titles and bodies are not, which is why every
// one of them is text this driver wrote. Read the transcript before
// sharing it.
//
//	make live LIVE_ARGS="-namespace example-group/scratch"
//
// It records what it sent, per tool option, in
// testdata/live-cover-record.tsv, which `gates live-cover` reads.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mmedum/gitlab-mcp/v4/internal/app"
	"github.com/mmedum/gitlab-mcp/v4/internal/config"
	"github.com/mmedum/gitlab-mcp/v4/internal/credentials"
	"github.com/mmedum/gitlab-mcp/v4/internal/gapi"
	"github.com/mmedum/gitlab-mcp/v4/scripts/internal/mcpstdio"
	"github.com/mmedum/gitlab-mcp/v4/scripts/internal/redact"
)

// options are what one run was asked to do.
type options struct {
	binary    string
	namespace string
	profile   string
	keep      bool
	record    string
	onlySpike string
}

func main() {
	var o options
	flag.StringVar(&o.binary, "bin", "./gitlab-mcp", "the server binary to drive")
	flag.StringVar(&o.namespace, "namespace", "", "the group the scratch projects are created in, which you own (required)")
	flag.StringVar(&o.profile, "profile", "", "the signed-in profile to use; empty takes the default")
	flag.BoolVar(&o.keep, "keep", false, "leave the scratch projects in place for a look afterwards")
	flag.StringVar(&o.record, "record", "testdata/live-cover-record.tsv", "where to write what the run sent")
	flag.StringVar(&o.onlySpike, "only-spike", "", "ask only this spike after seeding ("+aloneValues()+"), and drive no tool")
	flag.Parse()

	p := redact.NewPrinter(redact.NewRedactor(false))
	if o.namespace == "" {
		p.Fail("livegitlab: -namespace is required; the run creates its projects in -namespace and reads nothing else")
		os.Exit(2)
	}
	if o.onlySpike != "" && len(spikesFor(o.onlySpike)) == 0 {
		p.Fail("livegitlab: -only-spike takes %s; the other spikes are asked only by a full run", aloneValues())
		os.Exit(2)
	}
	err := run(context.Background(), o, p)
	p.Summary()
	if err != nil {
		p.Fail("livegitlab: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options, p *redact.Printer) error {
	red := p.Redactor()
	red.Known(redact.KindPath, o.namespace)
	// Built from nothing, so a test instance set in the shell cannot
	// redirect the run: it is always gitlab.com.
	// The profile is read here and passed to both servers the run starts.
	env := map[string]string{}
	var profileEnv []string
	if o.profile != "" {
		env[config.EnvProfile] = o.profile
		profileEnv = []string{config.EnvProfile + "=" + o.profile}
	}
	getenv := func(k string) string { return env[k] }
	cfg, err := config.Load(nil, getenv)
	if err != nil {
		return err
	}
	// No logger: the driver prints through its printer and nothing else.
	settings, err := app.Resolve(cfg, app.Options{Env: getenv, Keyring: credentials.OSKeyring()})
	if err != nil {
		return err
	}
	if settings.CredentialsErr != nil {
		return fmt.Errorf("sign in first: %w", settings.CredentialsErr)
	}
	red.Known(redact.KindHost, settings.Instance.Host())
	client, err := settings.Client(nil, "livegitlab")
	if err != nil {
		return err
	}

	user, err := client.GetCurrentUser(ctx)
	if err != nil {
		return fmt.Errorf("read the signed-in account: %w", err)
	}
	red.Known(redact.KindUser, user.Username)
	// The display name and the numeric id identify the person as surely
	// as the username; commit authors print the name.
	red.Known(redact.KindUser, user.Name)
	red.Known(redact.KindID, itoa(user.ID))
	name, err := newRunName()
	if err != nil {
		return err
	}
	s := scratch{Namespace: o.namespace, Name: name, User: user.Username, Default: "main",
		Feature: "feature-" + name[len(name)-6:], Feature2: "draft-" + name[len(name)-6:],
		File: "notes/live.md", Label: "live-" + name[len(name)-6:], Label2: "live-" + name[len(name)-6:] + "-b",
		Milestone: "Live milestone " + name}
	p.Sayf("run %s against the %s instance, in %s", name, app.InstanceKind(settings.Instance), o.namespace)

	projects, err := seed(ctx, client, &s, red)
	defer func() {
		if o.keep {
			p.Sayf("\n-keep: the scratch projects and subgroup stay in %s; delete them by hand", o.namespace)
			return
		}
		deleteScratch(client, projects, s.GroupID, app.InstanceKind(settings.Instance) == "gitlab.com", p)
	}()
	if err != nil {
		return fmt.Errorf("seed the scratch projects: %w", err)
	}
	// A full run waits for the pipeline the plan reads; a spike asked
	// alone waits only when it reads it too.
	asked := spikesFor(o.onlySpike)
	if o.onlySpike == "" || slices.ContainsFunc(asked, func(sp spike) bool { return sp.afterCI }) {
		if err := waitForCI(ctx, client, &s, p); err != nil {
			return err
		}
	}
	askSpikes(ctx, settings, s, asked, p)
	if o.onlySpike != "" {
		return nil
	}

	images, cleanup, err := writeImages(&s, red)
	if err != nil {
		return err
	}
	defer cleanup()

	serverEnv := append([]string{config.EnvLogLevel + "=info", config.EnvUploadDirs + "=" + images}, profileEnv...)
	rec := newRecorder()
	// The default surface first, then a second server with Ship,
	// Destructive and every toolset on, its writes confined to the
	// maintainer's group: the first run also shows the flags' tools
	// are not there without them.
	unexpected, _, err := session(o.binary, serverEnv, rec, plan(s), s, p)
	if err != nil {
		return err
	}
	p.Say("\n=== with Ship, Destructive and every toolset ===")
	flagged := append(slices.Clone(serverEnv), config.EnvEnableShip+"=true", config.EnvEnableDestructive+"=true",
		config.EnvToolsets+"="+config.ToolsetAll, config.EnvWriteNamespaces+"="+o.namespace)
	more, surface, err := session(o.binary, flagged, rec, shipDestructiveAndToolsets(s), s, p)
	if err != nil {
		return err
	}
	unexpected += more
	if missing := rec.missing(surface); len(missing) > 0 {
		p.Sayf("\nnot sent this run (%d): %s", len(missing), strings.Join(missing, ", "))
	}
	header := fmt.Sprintf("run of %s against a %s instance", time.Now().UTC().Format("2006-01-02"), app.InstanceKind(settings.Instance))
	if err := rec.write(o.record, header); err != nil {
		return fmt.Errorf("write %s: %w", o.record, err)
	}
	p.Sayf("recorded what was sent in %s", o.record)
	if unexpected > 0 {
		return fmt.Errorf("%d call(s) did not behave as expected; read the transcript", unexpected)
	}
	p.Say("every call behaved as expected")
	return nil
}

// liveMP4 is the start of an MP4 the run writes: an ftyp box with the
// mp41 brand, then an empty mdat box. It holds no frames; the step checks
// that GitLab takes it and answers with Markdown that embeds it.
const liveMP4 = "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp41\x00\x00\x00\x08mdat"

// liveWebM is the start of a WebM the run writes: an EBML header whose
// DocType is webm, then a Segment of unknown size. It holds no frames.
const liveWebM = "\x1a\x45\xdf\xa3\x87\x42\x82\x84webm\x18\x53\x80\x67\x01\xff\xff\xff\xff\xff\xff\xff"

// writeImages generates what upload_file sends: a PNG, an MP4, a WebM and
// a text file in a directory the server may read from, and a PNG in one beside
// it, which it may not. Their parent is masked in the transcript, and removed when
// the run ends or this fails.
func writeImages(s *scratch, red *redact.Redactor) (allowed string, cleanup func(), err error) {
	parent, err := os.MkdirTemp("", "gitlab-mcp-live-images-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(parent) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	red.Known(redact.KindPath, parent)
	allowed, outside := filepath.Join(parent, "allowed"), filepath.Join(parent, "outside")
	var img bytes.Buffer
	if err = png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		return "", nil, err
	}
	s.Image = filepath.Join(allowed, "live-mock-up.png")
	s.MP4 = filepath.Join(allowed, "live-recording.mp4")
	s.WebM = filepath.Join(allowed, "live-recording.webm")
	s.NotImage = filepath.Join(allowed, "live-notes.txt")
	s.Outside = filepath.Join(outside, "live-outside.png")
	for path, data := range map[string][]byte{s.Image: img.Bytes(), s.MP4: []byte(liveMP4), s.WebM: []byte(liveWebM),
		s.NotImage: []byte("Plain text the live run wrote.\n"), s.Outside: img.Bytes()} {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", nil, err
		}
		if err = os.WriteFile(path, data, 0o600); err != nil {
			return "", nil, err
		}
	}
	return allowed, cleanup, nil
}

// session starts a server with env, drives steps through it, and
// returns how many behaved unexpectedly and the surface it registered.
func session(binary string, env []string, rec *recorder, steps []step, s scratch, p *redact.Printer) (int, map[string][]string, error) {
	sess, err := mcpstdio.Start(binary, mcpstdio.Config{Env: env})
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = sess.Close() }()
	sess.OnCall(rec.Sent)
	init, err := sess.Initialize("", "livegitlab")
	if err != nil {
		return 0, nil, err
	}
	p.Sayf("protocol %v; %d tools registered", init["protocolVersion"], len(sess.Options()))
	unexpected, err := drive(sess, steps, s, p)
	if err != nil {
		return unexpected, nil, err
	}
	for _, line := range sess.StderrTail(20) {
		p.Say("stderr | " + line)
	}
	return unexpected, sess.Options(), nil
}

// drive sends every step, refusing one that would read outside the
// scratch project before it goes out.
func drive(sess *mcpstdio.Session, steps []step, s scratch, p *redact.Printer) (int, error) {
	unexpected := 0
	saved := map[string]any{}
	for _, st := range steps {
		if err := confined(st, s); err != nil {
			return unexpected, fmt.Errorf("the step %q reads outside the scratch project, and the driver reads only what it wrote: %w",
				st.name, err)
		}
		if st.pause > 0 {
			time.Sleep(st.pause)
		}
		args, missing := fill(st.args, saved)
		if missing != "" {
			unexpected++
			p.Sayf("%s\n!! not sent: %s was never saved by an earlier step", banner(st), missing)
			continue
		}
		if st.until != nil && !waitUntil(sess, st, args, saved, p) {
			unexpected++
		}
		for {
			p.Sayf("%s %s", banner(st), mcpstdio.Encode(args))
			switch {
			case st.anyOutcome:
				p.Sayf("(either outcome is a finding: %s)", st.why)
			case st.expectError && st.why != "":
				p.Sayf("(expecting a refusal: %s)", st.why)
			case st.expectError:
				p.Say("(expecting a refusal)")
			}
			res, err := sess.CallTool(st.tool, args)
			if err != nil {
				return unexpected, err
			}
			// Ids the call made are masked before anything is printed.
			learnIDs(p.Redactor(), res.Structured)
			p.Say(res.Text)
			if !res.IsError {
				save(st.save, res.Structured, saved)
			}
			if problem := judge(st, res.IsError, res.Text); problem != "" {
				unexpected++
				p.Say("!! " + problem)
			}
			next := nextPageToken(res.Structured)
			if !st.paged || res.IsError || next == "" || args["page_token"] != nil {
				break
			}
			args = copyWith(args, "page_token", next)
		}
	}
	return unexpected, nil
}

// waitUntil sends a step until its until value moves, unprinted, and
// says so when it never does.
func waitUntil(sess *mcpstdio.Session, st step, args, saved map[string]any, p *redact.Printer) bool {
	w := *st.until
	deadline := time.Now().Add(w.within)
	for {
		res, err := sess.CallTool(st.tool, args)
		if err == nil && !res.IsError && w.moved(res.Structured, saved) {
			return true
		}
		if time.Now().After(deadline) {
			p.Sayf("%s\n!! %s did not move from the value saved as %s within %v", banner(st), w.path, w.saved, w.within)
			return false
		}
		time.Sleep(w.every)
	}
}

// banner is what the transcript prints above a step: its name, then its
// tool.
func banner(st step) string {
	return fmt.Sprintf("\n=== %s ===\n%s", st.name, st.tool)
}

func copyWith(m map[string]any, k string, v any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for key, val := range m {
		out[key] = val
	}
	out[k] = v
	return out
}

// deleteScratch deletes the run's projects, then its subgroup, saying
// what it could not delete.
func deleteScratch(client *gapi.Client, projects []int64, group int64, gitlabCom bool, p *redact.Printer) {
	for _, id := range projects {
		if err := client.Do(context.Background(), gapi.Call{Method: "DELETE", Path: "projects/{}",
			Args: []string{itoa(id)}, Name: "live_delete_project"}, nil); err != nil {
			p.Sayf("!! could not delete scratch project %s: %v", redact.ID(itoa(id)), err)
			continue
		}
		p.Sayf("deleted scratch project %s", redact.ID(itoa(id)))
	}
	if group != 0 {
		if err := client.Do(context.Background(), gapi.Call{Method: "DELETE", Path: "groups/{}",
			Args: []string{itoa(group)}, Name: "live_delete_group"}, nil); err != nil {
			p.Sayf("!! could not delete the scratch subgroup %s: %v", redact.ID(itoa(group)), err)
		} else {
			p.Sayf("deleted the scratch subgroup %s", redact.ID(itoa(group)))
		}
	}
	if (len(projects) > 0 || group != 0) && gitlabCom {
		p.Say("gitlab.com may delay a deletion: what is marked now is removed after the retention period")
	}
}

// scratchProject is what the driver reads of a project it made.
type scratchProject struct {
	ID                int64  `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	WebURL            string `json:"web_url"`
}

// createProject makes a private scratch project named name in the
// namespace ns.
func createProject(ctx context.Context, c *gapi.Client, name string, ns int64, readme bool, branch string) (scratchProject, error) {
	var project scratchProject
	body := map[string]any{"name": name, "path": name, "namespace_id": ns, "visibility": "private",
		"initialize_with_readme": readme, "default_branch": branch,
		"description": "A scratch project the live driver made for one run."}
	if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects", Body: body, Name: "live_create_project"}, &project); err != nil {
		return project, fmt.Errorf("create a scratch project: %w", err)
	}
	return project, nil
}

// seedSubgroup makes the run's private subgroup under the namespace,
// where the second project goes.
func seedSubgroup(ctx context.Context, c *gapi.Client, s *scratch, parent int64, red *redact.Redactor) error {
	var group struct {
		ID       int64  `json:"id"`
		FullPath string `json:"full_path"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "groups", Body: map[string]any{"name": s.Name + "-g", "path": s.Name + "-g",
		"parent_id": parent, "visibility": "private", "description": "A scratch subgroup the live driver made for one run."},
		Name: "live_create_group"}, &group); err != nil {
		return fmt.Errorf("create the scratch subgroup: %w", err)
	}
	s.GroupID, s.GroupPath = group.ID, group.FullPath
	red.Known(redact.KindPath, group.FullPath)
	red.Known(redact.KindID, itoa(group.ID))
	return seedEpics(ctx, c, s, red)
}

// seedEpics writes a parent epic and a child in the run's subgroup. Epics
// are a Premium feature: a group without it refuses the create
// [forbidden], and the epics stay unset, so the steps expect that refusal.
func seedEpics(ctx context.Context, c *gapi.Client, s *scratch, red *redact.Redactor) error {
	var parent, child struct {
		ID  int64 `json:"id"`
		IID int64 `json:"iid"`
	}
	err := c.Do(ctx, gapi.Call{Method: "POST", Path: "groups/{}/epics", Args: []string{itoa(s.GroupID)},
		Body: map[string]any{"title": "Live epic " + s.Name, "description": "An epic the live run wrote, with a child epic."},
		Name: "live_seed"}, &parent)
	if gapi.IsClass(err, gapi.ClassForbidden) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create the scratch epic: %w", err)
	}
	if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "groups/{}/epics", Args: []string{itoa(s.GroupID)},
		Body: map[string]any{"title": "Live child epic " + s.Name, "parent_id": parent.ID}, Name: "live_seed"}, &child); err != nil {
		return fmt.Errorf("create the scratch child epic: %w", err)
	}
	red.Known(redact.KindID, itoa(parent.ID))
	red.Known(redact.KindID, itoa(child.ID))
	s.Epic = parent.IID
	return nil
}

// seed creates the scratch projects and everything the plan reads,
// through the client with the profile's own token. Every title and body
// is written here, so nothing in a transcript is anybody else's words.
// It returns the ids of the projects it created, for the teardown, even
// when it fails part-way.
func seed(ctx context.Context, c *gapi.Client, s *scratch, red *redact.Redactor) ([]int64, error) {
	var ns struct {
		ID   int64  `json:"id"`
		Kind string `json:"kind"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "namespaces/{}", Args: []string{s.Namespace}, Name: "live_namespace"}, &ns); err != nil {
		return nil, fmt.Errorf("read the namespace: %w", err)
	}
	if ns.Kind != "group" {
		return nil, errors.New("-namespace must be a group: a personal namespace is where the account's own projects live")
	}
	// The second project sits in a subgroup of its own and has a dot in
	// its path, so the tools are driven through a dotted, nested path.
	if err := seedSubgroup(ctx, c, s, ns.ID, red); err != nil {
		return nil, err
	}
	var created []int64
	for i, at := range []struct {
		suffix string
		ns     int64
		path   *string
		webURL *string
	}{{"", ns.ID, &s.Path, &s.WebURL}, {".b", s.GroupID, &s.PathB, &s.WebURLB}} {
		project, err := createProject(ctx, c, s.Name+at.suffix, at.ns, i == 0, s.Default)
		if err != nil {
			return created, err
		}
		created = append(created, project.ID)
		red.Known(redact.KindPath, project.PathWithNamespace)
		red.Known(redact.KindID, itoa(project.ID))
		*at.path, *at.webURL = project.PathWithNamespace, project.WebURL
	}
	s.ID = created[0]
	// gitlab.com makes a new project refuse pipeline variables from
	// everyone; run_pipeline and play_job send them.
	if err := c.Do(ctx, gapi.Call{Method: "PUT", Path: "projects/{}", Args: []string{itoa(s.ID)},
		Body: map[string]any{"ci_pipeline_variables_minimum_override_role": "developer"}, Name: "live_project_settings"}, nil); err != nil {
		return created, fmt.Errorf("allow pipeline variables in the scratch project: %w", err)
	}
	id := itoa(s.ID)
	var commit struct {
		ID string `json:"id"`
	}
	for _, c2 := range []struct {
		branch, start, msg, content string
	}{
		{s.Default, "", "Add the live file", "# Live " + s.Name + "\n\nLine two.\nLine three.\n"},
		{s.Feature, s.Default, "Change the live file", "# Live " + s.Name + "\n\nLine two, changed.\nLine three.\n"},
		{s.Feature, "", "Tidy the live file", "# Live " + s.Name + "\n\nLine two, changed.\nLine three, tidied.\n"},
		{s.Feature2, s.Default, "Draft a change", "# Live " + s.Name + "\n\nLine two.\nLine three, drafted.\n"},
	} {
		first := c2.branch == s.Default
		action := "update"
		if first {
			action = "create"
		}
		actions := []any{
			map[string]any{"action": action, "file_path": s.File, "content": c2.content},
			map[string]any{"action": action, "file_path": "src/main.txt", "content": "synthetic source for " + c2.branch + ": " + c2.msg + "\n"},
		}
		if first {
			actions = append(actions, map[string]any{"action": "create", "file_path": ".gitlab-ci.yml", "content": ciConfig(*s)},
				map[string]any{"action": "create", "file_path": "ci/child.yml", "content": childConfig})
		}
		body := map[string]any{"branch": c2.branch, "commit_message": c2.msg, "actions": actions}
		if c2.start != "" {
			body["start_branch"] = c2.start
		}
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/repository/commits", Args: []string{id}, Body: body,
			Name: "live_commit"}, &commit); err != nil {
			return created, fmt.Errorf("commit to %s: %w", c2.branch, err)
		}
		if c2.branch == s.Default {
			s.SHA = commit.ID
		}
	}
	var item struct {
		IID int64 `json:"iid"`
		ID  int64 `json:"id"`
	}
	for i, title := range []string{"Live issue " + s.Name, "Second live issue " + s.Name} {
		body := map[string]any{"title": title, "labels": s.Label, "assignee_username": s.User,
			"description": "A synthetic issue for the live run.\n\nIt has two paragraphs so a budget has something to cut."}
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/issues", Args: []string{id}, Body: body, Name: "live_issue"}, &item); err != nil {
			return created, fmt.Errorf("create an issue: %w", err)
		}
		if i == 0 {
			s.Issue = item.IID
		} else {
			s.Issue2 = item.IID
		}
	}
	for i, text := range []string{"A synthetic comment for the live run.", "A second synthetic comment."} {
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/issues/{}/notes", Args: []string{id, itoa(s.Issue)},
			Body: map[string]any{"body": text}, Name: "live_note"}, &item); err != nil {
			return created, fmt.Errorf("comment on the issue: %w", err)
		}
		red.Known(redact.KindID, itoa(item.ID))
		if i == 0 {
			s.Note = item.ID
		}
	}
	for i, mr := range []struct{ source, title string }{
		{s.Feature, "Live merge request " + s.Name},
		{s.Feature2, "Draft: live merge request " + s.Name},
	} {
		body := map[string]any{"source_branch": mr.source, "target_branch": s.Default, "title": mr.title,
			"labels": s.Label, "description": "A synthetic merge request for the live run."}
		if i == 0 {
			// Links for get_issue, get_merge_request and get_commit to
			// read: the merge request closes the issue, and holds Feature.
			body["description"] = fmt.Sprintf("A synthetic merge request for the live run.\n\nCloses #%d.", s.Issue)
		}
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/merge_requests", Args: []string{id}, Body: body,
			Name: "live_merge_request"}, &item); err != nil {
			return created, fmt.Errorf("open a merge request: %w", err)
		}
		if i == 0 {
			s.MR = item.IID
		} else {
			s.MR2 = item.IID
		}
	}
	var thread struct {
		Notes []struct {
			ID int64 `json:"id"`
		} `json:"notes"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/merge_requests/{}/discussions", Args: []string{id, itoa(s.MR)},
		Body: map[string]any{"body": "A synthetic thread on the live merge request."}, Name: "live_discussion"}, &thread); err != nil {
		return created, fmt.Errorf("start a thread: %w", err)
	}
	for _, n := range thread.Notes {
		red.Known(redact.KindID, itoa(n.ID))
	}
	return created, seedPlanningAndDrafts(ctx, c, s, red)
}

// seedWrite is one POST the seed makes, and what it creates.
type seedWrite struct {
	path string
	args []string
	body map[string]any
	what string
}

// seedPlanningAndDrafts adds what readReviewCIAndPlanning needs: a
// second label, two milestones, two tags, to-do items on the run's issue
// and merge request, and enough draft review comments to fill more than
// one page.
func seedPlanningAndDrafts(ctx context.Context, c *gapi.Client, s *scratch, red *redact.Redactor) error {
	id := itoa(s.ID)
	writes := make([]seedWrite, 0, 14)
	writes = append(writes,
		seedWrite{"projects/{}/labels", []string{id}, map[string]any{"name": s.Label2, "color": "#00aa00",
			"description": "A second synthetic label for the live run."}, "a label"},
		seedWrite{"projects/{}/milestones", []string{id}, map[string]any{"title": s.Milestone,
			"description": "A synthetic milestone for the live run."}, "a milestone"},
		seedWrite{"projects/{}/milestones", []string{id}, map[string]any{"title": "Live milestone two " + s.Name}, "a second milestone"},
		seedWrite{"projects/{}/repository/tags", []string{id}, map[string]any{"tag_name": "v0.1.0", "ref": s.Default,
			"message": "A synthetic annotated tag for " + s.Name}, "an annotated tag"},
		seedWrite{"projects/{}/repository/tags", []string{id}, map[string]any{"tag_name": "v0.2.0", "ref": s.Feature}, "a lightweight tag"},
		seedWrite{"projects/{}/issues/{}/todo", []string{id, itoa(s.Issue)}, nil, "a to-do item on the issue"},
		seedWrite{"projects/{}/merge_requests/{}/todo", []string{id, itoa(s.MR)}, nil, "a to-do item on the merge request"},
	)
	// Seven drafts of about 5,000 characters: six fill the 30,000 budget
	// of list_review_comments, and the seventh starts a second page.
	for i := range 7 {
		writes = append(writes, seedWrite{"projects/{}/merge_requests/{}/draft_notes", []string{id, itoa(s.MR)},
			map[string]any{"note": fmt.Sprintf("Synthetic draft %d. ", i+1) + strings.Repeat("A synthetic draft review comment. ", 150)},
			"a draft review comment"})
	}
	// The first label came with the issues; its id is learned here.
	var labels []struct {
		ID int64 `json:"id"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "projects/{}/labels", Args: []string{id}, Name: "live_labels"}, &labels); err != nil {
		return fmt.Errorf("read the labels: %w", err)
	}
	for _, l := range labels {
		red.Known(redact.KindID, itoa(l.ID))
	}
	for _, w := range writes {
		// Every id a tool prints is one the run made; each is masked.
		var made struct {
			ID int64 `json:"id"`
		}
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: w.path, Args: w.args, Body: w.body, Name: "live_seed"}, &made); err != nil {
			return fmt.Errorf("create %s: %w", w.what, err)
		}
		if made.ID != 0 {
			red.Known(redact.KindID, itoa(made.ID))
		}
	}
	return seedBoards(ctx, c, s, red)
}

// seedBoards makes two issue boards, the first with a list for each of
// the run's labels, so list_boards has lists to read and a second page.
// A project has no board until one is made; label lists are Free, the
// other kinds paid.
func seedBoards(ctx context.Context, c *gapi.Client, s *scratch, red *redact.Redactor) error {
	id := itoa(s.ID)
	var labels []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "projects/{}/labels", Args: []string{id}, Name: "live_labels"}, &labels); err != nil {
		return fmt.Errorf("read the labels: %w", err)
	}
	var boardID int64
	for _, name := range []string{"Live board " + s.Name, "Live board two " + s.Name} {
		var board struct {
			ID int64 `json:"id"`
		}
		if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/boards", Args: []string{id},
			Body: map[string]any{"name": name}, Name: "live_seed"}, &board); err != nil {
			return fmt.Errorf("create a board: %w", err)
		}
		red.Known(redact.KindID, itoa(board.ID))
		if boardID == 0 {
			boardID = board.ID
		}
	}
	for _, want := range []string{s.Label2, s.Label} {
		for _, l := range labels {
			if l.Name != want {
				continue
			}
			var list struct {
				ID int64 `json:"id"`
			}
			if err := c.Do(ctx, gapi.Call{Method: "POST", Path: "projects/{}/boards/{}/lists", Args: []string{id, itoa(boardID)},
				Body: map[string]any{"label_id": l.ID}, Name: "live_seed"}, &list); err != nil {
				return fmt.Errorf("create a board list: %w", err)
			}
			red.Known(redact.KindID, itoa(list.ID))
		}
	}
	return nil
}

// ciConfig is the scratch project's CI: on the default branch a job that
// passes, a long job that prints a synthetic token and fails, with a
// synthetic JUnit report of two passing cases and one failing on that
// token, and a job allowed to fail; on any other branch the passing job alone, so a
// pipeline listing has more than one page at little cost. A trigger job
// starts a child pipeline that fails, so get_pipeline has one to name. The passing
// and the manual job declare an input, and the input slow adds a job that
// keeps its log open for the spike "where a job log's size shows without
// reading it". A merge request from an mrpipe- branch
// gets merge request pipelines, the passing job alone, for
// run_merge_request_pipeline; no other merge request does.
func ciConfig(s scratch) string {
	token := "glpat-" + "EXAMPLE" + strings.Repeat("0", 20)
	return `spec:
  inputs:
    greeting:
      default: hello
    slow:
      default: "no"
---
workflow:
  rules:
    - if: $CI_COMMIT_BRANCH
    - if: $CI_PIPELINE_SOURCE == "merge_request_event" && $CI_MERGE_REQUEST_SOURCE_BRANCH_NAME =~ /^mrpipe-/

default:
  image: alpine:3.20

variables:
  SLOW: $[[ inputs.slow ]]

build:
  stage: build
  inputs:
    target:
      default: scratch
  script:
    - echo "building ` + s.Name + ` $[[ inputs.greeting ]]"

deploy live:
  stage: build
  environment:
    name: live
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - echo "deploying ` + s.Name + `"

deploy review:
  stage: build
  environment:
    name: live-review
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - echo "deploying a review of ` + s.Name + `"

manual step:
  stage: build
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
      when: manual
      allow_failure: true
  inputs:
    target:
      default: scratch
  script:
    - echo "a step a person starts for ${{ job.inputs.target }}"
    # Still running when the run plays it a second time: GitLab plays a
    # finished manual job again, as a retry, but never a running one.
    - sleep 120

slow log:
  stage: build
  rules:
    - if: $SLOW == "yes"
  script:
    - i=0; while [ $i -lt 2000 ]; do echo "slow line $i"; i=$((i+1)); done
    - sleep 300

unit tests:
  stage: test
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - printf '\033[0Ksection_start:%s:live_output[collapsed=true]\r\033[0KSynthetic test output\n' "$(date +%s)"
    - i=0; while [ $i -lt 3000 ]; do echo "ok  example.test/pkg$i 0.01s"; i=$((i+1)); done
    - printf '\033[0Ksection_end:%s:live_output\r\033[0K\n' "$(date +%s)"
    - echo "the server refused token ` + token + `"
    - mkdir -p reports
    - echo "the report repeats token ` + token + `" > reports/summary.txt
    - echo "a second report, so a listing pages" > reports/second.txt
    - |
      cat > reports/junit.xml <<'XML'
      <?xml version="1.0" encoding="UTF-8"?>
      <testsuites>
        <testsuite name="live" tests="3" failures="1">
          <testcase classname="example.live" name="TestPasses" file="live/live_test.go" time="0.01"/>
          <testcase classname="example.live" name="TestAlsoPasses" file="live/live_test.go" time="0.02"/>
          <testcase classname="example.live" name="TestFails" file="live/live_test.go" time="0.5">
            <failure message="refused">live_test.go:12: the server refused token ` + token + `</failure>
          </testcase>
        </testsuite>
      </testsuites>
      XML
    - exit 1
  artifacts:
    when: always
    paths:
      - reports/
    reports:
      junit: reports/junit.xml

downstream:
  stage: test
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  trigger:
    include: ci/child.yml
    strategy: depend

# In the build stage, so a second failed job exists even when a build
# job fails and the test stage is skipped: list_jobs pages one at a time.
lint:
  stage: build
  allow_failure: true
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - echo "lint has nothing to say"
    - exit 1
`
}

// childConfig is the child pipeline the downstream trigger job starts:
// one job that fails, which fails the trigger job.
const childConfig = `child fails:
  image: alpine:3.20
  script:
    - echo "a child pipeline that fails"
    - exit 1
`

// waitForCI waits for the default branch's pipeline to finish and learns
// its id and two of its jobs. A pipeline that does not finish in time,
// or never starts because the account cannot use gitlab.com's runners,
// leaves them zero; the CI steps then show what GitLab says about it.
func waitForCI(ctx context.Context, c *gapi.Client, s *scratch, p *redact.Printer) error {
	id := itoa(s.ID)
	var pipelines []struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "projects/{}/pipelines", Args: []string{id},
			Query: url.Values{"sha": {s.SHA}, "ref": {s.Default}}, Name: "live_pipelines"}, &pipelines); err != nil {
			return fmt.Errorf("read the scratch pipelines: %w", err)
		}
		done := len(pipelines) > 0 && slices.Contains([]string{"success", "failed", "canceled", "skipped"}, pipelines[0].Status)
		if done {
			break
		}
		if time.Now().After(deadline) {
			// The ids stay zero, so the CI steps fail loudly rather than
			// read a pipeline still running and pass on empty answers.
			p.Say("!! the default branch's pipeline did not finish in time: the CI steps will fail")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Second):
		}
	}
	s.Pipeline = pipelines[0].ID
	red := p.Redactor()
	// Every branch's pipeline is printed somewhere: a merge request names
	// its head pipeline.
	var all []struct {
		ID int64 `json:"id"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "projects/{}/pipelines", Args: []string{id}, Name: "live_pipelines"}, &all); err != nil {
		return fmt.Errorf("read the scratch pipelines: %w", err)
	}
	for _, pl := range all {
		red.Known(redact.KindID, itoa(pl.ID))
	}
	p.Sayf("the default branch's pipeline %s is %s", redact.ID(itoa(s.Pipeline)), pipelines[0].Status)
	var jobs []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := c.Do(ctx, gapi.Call{Method: "GET", Path: "projects/{}/pipelines/{}/jobs", Args: []string{id, itoa(s.Pipeline)},
		Name: "live_jobs"}, &jobs); err != nil {
		return fmt.Errorf("read the scratch jobs: %w", err)
	}
	for _, j := range jobs {
		red.Known(redact.KindID, itoa(j.ID))
		switch j.Name {
		case "unit tests":
			s.JobFailed = j.ID
		case "build":
			s.JobPassed = j.ID
		case "manual step":
			s.JobManual = j.ID
		}
	}
	return nil
}
