package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmedum/gitlab-mcp/v4/scripts/internal/redact"
)

func sampleScratch() scratch {
	return scratch{
		Namespace: "example-group/scratch", Name: "gitlab-mcp-live-20260926-0a0b0c",
		Path: "example-group/scratch/gitlab-mcp-live-20260926-0a0b0c", ID: 1234,
		WebURL:  "https://gitlab.example.com/example-group/scratch/gitlab-mcp-live-20260926-0a0b0c",
		PathB:   "example-group/scratch/gitlab-mcp-live-20260926-0a0b0c-g/gitlab-mcp-live-20260926-0a0b0c.b",
		WebURLB: "https://gitlab.example.com/example-group/scratch/gitlab-mcp-live-20260926-0a0b0c-g/gitlab-mcp-live-20260926-0a0b0c.b",
		GroupID: 99, GroupPath: "example-group/scratch/gitlab-mcp-live-20260926-0a0b0c-g", Epic: 1,
		Default: "main", Feature: "feature-0a0b0c", Feature2: "draft-0a0b0c", File: "notes/live.md",
		SHA: strings.Repeat("a", 40), Issue: 1, Issue2: 2, MR: 1, MR2: 2, Note: 77, User: "alice", Label: "live-0a0b0c",
		Label2: "live-0a0b0c-b", Milestone: "Live milestone gitlab-mcp-live-20260926-0a0b0c", Pipeline: 5001, JobFailed: 6001,
		JobPassed: 6002, JobManual: 6003, Image: "/tmp/live-images/live-mock-up.png", NotImage: "/tmp/live-images/live-notes.txt",
		MP4: "/tmp/live-images/live-recording.mp4", WebM: "/tmp/live-images/live-recording.webm", Outside: "/tmp/live-outside/live-outside.png",
	}
}

type baselineTool struct {
	Name        string `json:"name"`
	InputSchema struct {
		Properties map[string]any `json:"properties"`
	} `json:"inputSchema"`
}

// baselineTools reads the committed surface.
func baselineTools(t *testing.T) []baselineTool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "schema-baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Tools []baselineTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d.Tools
}

func TestRunName(t *testing.T) {
	got, err := runName(time.Date(2026, 9, 26, 23, 30, 0, 0, time.FixedZone("x", -3*3600)), bytes.NewReader([]byte{0x0a, 0x0b, 0x0c}))
	if err != nil {
		t.Fatal(err)
	}
	if got != "gitlab-mcp-live-20260927-0a0b0c" {
		t.Errorf("runName = %q", got)
	}
	if _, err := runName(time.Now(), bytes.NewReader(nil)); err == nil {
		t.Error("a name without randomness was accepted")
	}
}

// The plan sends every option of every tool the committed surface has.
// The surface is read from the baseline, so a tool added without a step
// fails here before it fails live-cover after a run.
func TestThePlanDrivesEveryOption(t *testing.T) {
	d := baselineTools(t)
	if len(d) < 10 {
		t.Fatalf("the baseline has %d tools", len(d))
	}
	sent := map[string]bool{}
	for _, st := range slices.Concat(plan(sampleScratch()), shipDestructiveAndToolsets(sampleScratch())) {
		sent[st.tool+".*"] = true
		for k := range st.args {
			sent[st.tool+"."+k] = true
		}
		if st.paged {
			sent[st.tool+".page_token"] = true
		}
	}
	var missing []string
	for _, tool := range d {
		if !sent[tool.Name+".*"] {
			missing = append(missing, tool.Name+".*")
		}
		for opt := range tool.InputSchema.Properties {
			if !sent[tool.Name+"."+opt] {
				missing = append(missing, tool.Name+"."+opt)
			}
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("the plan never sends: %s", strings.Join(missing, ", "))
	}
}

// Every tool of the committed surface has a confinement rule, so a new
// tool cannot be driven before someone decides what keeps it in the run.
func TestEveryToolHasARule(t *testing.T) {
	for _, tool := range baselineTools(t) {
		if _, ok := rules[tool.Name]; !ok {
			t.Errorf("%s has no confinement rule in rules", tool.Name)
		}
	}
}

func TestEveryStepStaysInTheScratchProject(t *testing.T) {
	premium, free := sampleScratch(), sampleScratch()
	free.Epic = 0
	for _, s := range []scratch{premium, free} {
		for _, st := range slices.Concat(plan(s), shipDestructiveAndToolsets(s)) {
			if err := confined(st, s); err != nil {
				t.Errorf("%v", err)
			}
		}
	}
}

// Every step has a name, and no two share one: a comment cites a step by
// its name, and the transcript prints it above the call.
func TestEveryStepHasANameOfItsOwn(t *testing.T) {
	s := sampleScratch()
	seen := map[string]bool{}
	for _, st := range slices.Concat(plan(s), shipDestructiveAndToolsets(s)) {
		switch {
		case st.name == "":
			t.Errorf("a %s step has no name", st.tool)
		case seen[st.name]:
			t.Errorf("two steps are named %q", st.name)
		}
		seen[st.name] = true
	}
}

func TestConfinedRefusesAStepOutside(t *testing.T) {
	s := sampleScratch()
	cases := []struct {
		st   step
		want string
	}{
		{step{tool: "get_project", args: map[string]any{"project": "example-group/other"}}, "not the scratch project"},
		{step{tool: "get_project", args: map[string]any{"project": 99}}, "not the scratch project"},
		{step{tool: "get_group", args: map[string]any{"group": s.Namespace}}, "the group is the run's subgroup"},
		{step{tool: "get_group", args: map[string]any{"group": int64(98)}}, "the group is the run's subgroup"},
		{step{tool: "search_issues", args: map[string]any{"group": "example-group/scratch"}}, "carry the run's word"},
		{step{tool: "search_issues", args: map[string]any{"group": "example-group", "search": s.Name}}, "carry the run's word"},
		{step{tool: "search_merge_requests", args: map[string]any{"state": "opened"}}, "instance-wide search must carry"},
		{step{tool: "search_projects", args: map[string]any{"search": "other"}}, "instance-wide search must carry"},
		{step{tool: "resolve_url", args: map[string]any{"url": "https://gitlab.example.com/example-group/other/-/issues/1"}}, "not inside"},
		{step{tool: "resolve_url", args: map[string]any{"url": s.WebURL + "-evil/-/issues/1"}}, "not inside"},
		{step{tool: "search", args: map[string]any{"scope": "blobs", "search": "password"}}, "instance-wide search must carry"},
		{step{tool: "list_members", args: map[string]any{"project": s.Path}}, "the run's own account only"},
		{step{tool: "list_members", args: map[string]any{"project": s.Path, "query": "bob"}}, "the run's own account only"},
		{step{tool: "find_users", args: map[string]any{"search": "bob"}}, "the run's own username"},
		{step{tool: "find_users", args: map[string]any{"username": "bob"}}, "the run's own username"},
		{step{tool: "list_labels", args: map[string]any{"project": s.Path}}, "project_only"},
		{step{tool: "list_milestones", args: map[string]any{"project": s.Path, "include_ancestors": true}}, "not the run's"},
		{step{tool: "list_todos", args: map[string]any{"state": "pending"}}, "scratch project only"},
		{step{tool: "get_job_log", args: map[string]any{"job_id": 1}}, "scratch project only"},
		{step{tool: "upload_file", args: map[string]any{"project": s.Path, "path": "/home/example/.ssh/id_ed25519"}}, "the run generated"},
		{step{tool: "list_everything", args: map[string]any{}}, "no confinement rule"},
		{step{tool: "create_issue", args: map[string]any{"project": s.PathB, "title": "t"}}, "not the scratch project"},
		{step{tool: "search_epics", args: map[string]any{"group": s.Namespace, "search": s.Name}}, "the run's subgroup"},
		{step{tool: "get_epic", args: map[string]any{"group": "example-group", "iid": 1}}, "the group is the run's subgroup"},
		{step{tool: "resolve_url", args: map[string]any{"url": s.WebURLB + "/-/issues/1"}}, "not inside"},
	}
	for _, tc := range cases {
		err := confined(tc.st, s)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %v: err = %v, want %q", tc.st.tool, tc.st.args, err, tc.want)
		}
	}
	for _, v := range []any{s.Path, s.WebURL, int64(1234), 1234, float64(1234)} {
		if err := confined(step{tool: "get_project", args: map[string]any{"project": v}}, s); err != nil {
			t.Errorf("project %v (%T) was refused: %v", v, v, err)
		}
	}
}

func TestNextPageToken(t *testing.T) {
	cases := map[string]string{
		`{"listing":{"next_page_token":"abc","complete":false}}`: "abc",
		`{"listing":{"next_page_token":null,"complete":true}}`:   "",
		`{"items":[]}`: "",
		`not json`:     "",
	}
	for in, want := range cases {
		if got := nextPageToken(json.RawMessage(in)); got != want {
			t.Errorf("nextPageToken(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestTheRecorderWritesWhatWasSent(t *testing.T) {
	r := newRecorder()
	r.Sent("get_issue", map[string]any{"project": "p", "iid": 1})
	r.Sent("get_issue", map[string]any{"project": "p", "iid": 2, "offset": 5})
	r.Sent("get_me", map[string]any{})
	surface := map[string][]string{"get_issue": {"iid", "offset", "project"}, "get_me": nil, "list_tree": {"project"}}
	if got := strings.Join(r.missing(surface), ","); got != "list_tree.*,list_tree.project" {
		t.Errorf("missing = %s", got)
	}
	path := filepath.Join(t.TempDir(), "record.tsv")
	if err := r.write(path, "run of 2026-09-26 against a gitlab.com instance"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Written by scripts/livegitlab at the end of a run; do not edit.\n" +
		"# run of 2026-09-26 against a gitlab.com instance\n" +
		"# Columns: tool.option (tool.* for the call itself), times sent.\n" +
		"get_issue.*\t2\nget_issue.iid\t2\nget_issue.offset\t1\nget_issue.project\t2\nget_me.*\t1\n"
	if string(raw) != want {
		t.Errorf("record =\n%s\nwant\n%s", raw, want)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("the write left %d files", len(entries))
	}
}

func TestSavedValuesFillLaterSteps(t *testing.T) {
	saved := map[string]any{}
	save(map[string]string{"iid": "iid", "first": "todos.0.id", "none": "todos.9.id", "deep": "a.b", "picked": "rules.name=b/*.version",
		"unpicked": "rules.name=c.version"},
		json.RawMessage(`{"iid": 7, "todos": [{"id": 95001}], "a": {"b": "x"}, "rules": [{"name": "a", "version": "v1"}, {"name": "b/*", "version": "v2"}]}`), saved)
	if saved["iid"] != float64(7) || saved["first"] != float64(95001) || saved["deep"] != "x" || saved["picked"] != "v2" {
		t.Errorf("saved = %v", saved)
	}
	for _, key := range []string{"none", "unpicked"} {
		if _, ok := saved[key]; ok {
			t.Errorf("%s was saved: %v", key, saved[key])
		}
	}
	args, missing := fill(map[string]any{"iid": "{{iid}}", "ids": []any{"{{first}}"}, "nested": map[string]any{"x": "{{deep}}"},
		"plain": "text"}, saved)
	if missing != "" || args["iid"] != float64(7) || args["ids"].([]any)[0] != float64(95001) ||
		args["nested"].(map[string]any)["x"] != "x" || args["plain"] != "text" {
		t.Errorf("filled = %v, missing %q", args, missing)
	}
	if _, missing := fill(map[string]any{"iid": "{{never}}"}, saved); missing != "never" {
		t.Errorf("missing = %q", missing)
	}
}

// A step that waits on background work goes on once the value it
// watches differs from the one saved, and not before.
func TestWaitForSeesTheValueMove(t *testing.T) {
	w := waitFor{path: "versions.0.id", saved: "v1"}
	saved := map[string]any{"v1": float64(120001)}
	for _, c := range []struct {
		result string
		want   bool
	}{
		{`{"versions": [{"id": 120001}]}`, false},
		{`{"versions": []}`, false},
		{`{"versions": [{"id": 120002}, {"id": 120001}]}`, true},
	} {
		if got := w.moved(json.RawMessage(c.result), saved); got != c.want {
			t.Errorf("moved(%s) = %v, want %v", c.result, got, c.want)
		}
	}
}

func TestIdsAResultCarriesAreMasked(t *testing.T) {
	red := redact.NewRedactor(false)
	learnIDs(red, json.RawMessage(`{"note_id": 123456, "iid": 12, "items": [{"id": 95001}], "additions": 5000}`))
	got := red.Do("note 123456, item 95001, iid 12, 5000 lines")
	if strings.Contains(got, "123456") || strings.Contains(got, "95001") {
		t.Errorf("ids are shown: %s", got)
	}
	if !strings.Contains(got, "iid 12") || !strings.Contains(got, "5000 lines") {
		t.Errorf("a small iid or a count was masked: %s", got)
	}
}

func TestWritesNameOnlyTheRunsAccount(t *testing.T) {
	s := sampleScratch()
	for _, st := range []step{
		{tool: "create_issue", args: map[string]any{"project": s.Path, "title": "x", "assignees": []any{"someone-else"}}},
		{tool: "update_merge_request", args: map[string]any{"project": s.Path, "iid": 1, "add_reviewers": []any{"someone-else"}}},
		{tool: "mark_todos_done", args: map[string]any{"ids": []any{95001}}},
	} {
		if confined(st, s) == nil {
			t.Errorf("%s %v was allowed", st.tool, st.args)
		}
	}
	ok := step{tool: "create_issue", args: map[string]any{"project": s.Path, "title": "x", "assignees": []any{s.User}}}
	if err := confined(ok, s); err != nil {
		t.Errorf("the run's own account was refused: %v", err)
	}
}

// A step's outcome is judged by whether it was refused and, when the step
// names one, by the refusal's class.
func TestJudge(t *testing.T) {
	for _, c := range []struct {
		name    string
		st      step
		isError bool
		text    string
		want    string
	}{
		{"a result, as expected", step{}, false, "done", ""},
		{"a refusal, unexpected", step{}, true, "[stale] moved", "unexpected tool error"},
		{"a result where a refusal was due", step{expectError: true}, false, "done", "expected a refusal and got a result"},
		{"any refusal", step{expectError: true}, true, "[conflict] busy", ""},
		{"the refusal named", step{expectError: true, errorClass: "stale"}, true, "[stale] moved", ""},
		{"another refusal", step{expectError: true, errorClass: "stale"}, true, "[conflict] busy", "expected a [stale] refusal"},
		{"either outcome", step{anyOutcome: true, errorClass: "stale"}, true, "[conflict] busy", ""},
		{"the refusal's words", step{expectError: true, errorClass: "invalid", errorHas: "scope"}, true, "[invalid] scope=all", ""},
		{"the class without the words", step{expectError: true, errorClass: "invalid", errorHas: "scope"}, true, "[invalid] milestone",
			"expected the refusal to say scope"},
	} {
		if got := judge(c.st, c.isError, c.text); got != c.want {
			t.Errorf("%s: judge = %q, want %q", c.name, got, c.want)
		}
	}
}

// The probe JPEG decodes as a JPEG and names the probe's maker in its
// Exif, which the spike asks GitLab to remove; a plain JPEG names none.
func TestExifJPEG(t *testing.T) {
	data, err := exifJPEG()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
		t.Errorf("the probe is not a JPEG: %v", err)
	}
	if !keepsProbeMake(data) || !bytes.Contains(data[:40], []byte("Exif\x00\x00II*")) {
		t.Errorf("the probe carries no Exif segment naming its maker: % x", data[:min(64, len(data))])
	}
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	if keepsProbeMake(plain.Bytes()) {
		t.Error("a JPEG without the tag was read as naming the maker")
	}
}
