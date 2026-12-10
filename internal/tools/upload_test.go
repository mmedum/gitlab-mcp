package tools

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmedum/gitlab-mcp/v4/internal/config"
	"github.com/mmedum/gitlab-mcp/v4/internal/gapi/gitlabtest"
)

// upload_file against the in-memory instance: what it sends, who the
// result says can open the image, where it may read from, and that a
// lost answer is not sent again. Which files it refuses is
// internal/localimage's test; here one refusal shows the check runs
// before anything is sent.

// firstSecret is the secret the in-memory instance gives its first
// upload.
const firstSecret = "00000000000000000000000000080001"

// pngFile writes a generated PNG and returns its path and bytes.
func pngFile(t *testing.T, dir, name string) (string, []byte) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, b.Bytes()
}

// mp4Head is the start of a generated MP4: an ftyp box with the mp41
// brand, then an empty mdat box.
const mp4Head = "\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp41\x00\x00\x00\x08mdat"

// webmHead is the start of a generated WebM: an EBML header whose
// DocType is webm, then a Segment of unknown size.
const webmHead = "\x1a\x45\xdf\xa3\x87\x42\x82\x84webm\x18\x53\x80\x67\x01\xff\xff\xff\xff\xff\xff\xff"

// mediaFile writes data at name in dir and returns its path.
func mediaFile(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// uploadPosts counts the uploads sent.
func uploadPosts(h *harness) int {
	n := 0
	for _, r := range h.gl.Requests() {
		if r.Method == http.MethodPost && strings.HasSuffix(r.EscapedPath, "/uploads") {
			n++
		}
	}
	return n
}

// uploadHarness is a harness whose upload_file may read from one
// directory, beside cfg, and that directory.
func uploadHarness(t *testing.T, cfg config.Config) (*harness, string) {
	t.Helper()
	cfg.UploadDirs = []string{t.TempDir()}
	return newHarness(t, harnessOptions{cfg: cfg}), cfg.UploadDirs[0]
}

func TestUploadFile(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	path, data := pngFile(t, dir, "mock-up.png")
	text, out := h.ok("upload_file", map[string]any{"project": alpha, "path": path})
	want := map[string]any{
		"outcome": "uploaded", "filename": "mock-up.png", "content_type": "image/png", "size": float64(len(data)),
		"markdown":  "![mock-up](/uploads/" + firstSecret + "/mock-up.png)",
		"url":       "/uploads/" + firstSecret + "/mock-up.png",
		"full_path": "/-/project/2001/uploads/" + firstSecret + "/mock-up.png",
		"alt":       "mock-up", "upload_id": float64(80001), "media_requires_sign_in": true, "link_opens_for": "anyone_with_link",
		"dry_run": false, "would_send": nil,
	}
	for k, v := range want {
		if got := get(out, k); got != v {
			t.Errorf("%s = %v, want %v", k, got, v)
		}
	}
	if get(out, "target", "visibility") != "public" || get(out, "target", "project", "path") != alpha {
		t.Errorf("target = %v", get(out, "target"))
	}
	ups := h.gl.Uploads(alpha)
	if len(ups) != 1 || !bytes.Equal(ups[0].Data, data) || ups[0].Filename != "mock-up.png" || ups[0].ContentType != "image/png" ||
		ups[0].User != "alice" || uploadPosts(h) != 1 {
		t.Errorf("GitLab received %d upload(s) in %d request(s): %+v", len(ups), uploadPosts(h), ups)
	}
	for _, line := range []string{
		"Uploaded mock-up.png.",
		"Image: mock-up.png, image/png, ",
		"Markdown, for this project's issues, merge requests and comments: `![mock-up](/uploads/" + firstSecret + "/mock-up.png)`",
		"From another project, link it as /-/project/2001/uploads/" + firstSecret + "/mock-up.png on gitlab.com.",
		"Note: In this public project anyone with an image's link can open it, signed in or not.",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("the text lacks %q:\n%s", line, text)
		}
	}
}

// An image is sent under the extension its bytes show, which is what
// makes GitLab's Markdown embed it rather than link it.
func TestAnUploadIsNamedForItsBytes(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	path, _ := pngFile(t, dir, "diagram.txt")
	_, out := h.ok("upload_file", map[string]any{"project": alpha, "path": path})
	if get(out, "filename") != "diagram.png" || get(out, "markdown") != "![diagram](/uploads/"+firstSecret+"/diagram.png)" {
		t.Errorf("result = %v", out)
	}
}

// Who can open an uploaded image by its link follows the project's
// visibility and its "Require authentication to view media files".
func TestWhoCanOpenAnUpload(t *testing.T) {
	cases := []struct {
		name     string
		project  string
		setting  *bool
		reach    string
		sentence string
	}{
		{"public", alpha, ptr(true), "anyone_with_link", "In this public project anyone with an image's link can open it"},
		{"private, sign-in required", gitlabtest.ProjectBeta, ptr(true), "project_readers",
			"Only people signed in who can see this private project can open an image by its link"},
		{"private, sign-in not required", gitlabtest.ProjectBeta, ptr(false), "anyone_with_link",
			"In this private project anyone with an image's link can open it, signed in or not"},
		{"private, not said", gitlabtest.ProjectBeta, nil, "unknown",
			"unless it does, anyone with an image's link can open it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, dir := uploadHarness(t, config.Config{})
			h.gl.SetMediaAuth(c.project, c.setting)
			path, _ := pngFile(t, dir, "shot.png")
			text, out := h.ok("upload_file", map[string]any{"project": c.project, "path": path})
			var setting any
			if c.setting != nil {
				setting = *c.setting
			}
			if get(out, "link_opens_for") != c.reach || get(out, "media_requires_sign_in") != setting {
				t.Errorf("link_opens_for %v, media_requires_sign_in %v; want %s, %v", get(out, "link_opens_for"),
					get(out, "media_requires_sign_in"), c.reach, setting)
			}
			if !strings.Contains(text, c.sentence) {
				t.Errorf("the text lacks %q:\n%s", c.sentence, text)
			}
		})
	}
}

// A dry run reads and checks the image and the project, and sends
// nothing; a file that is no image is refused before any request at all.
func TestUploadFileSendsNothingUntilItMay(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	path, data := pngFile(t, dir, "shot.png")
	text, out := h.ok("upload_file", map[string]any{"project": alpha, "path": path, "dry_run": true})
	if get(out, "outcome") != "dry_run" || get(out, "would_send", "operation") != "upload the image to the project" ||
		get(out, "markdown") != "" || get(out, "size") != float64(len(data)) || !strings.HasPrefix(text, "Dry run: nothing was written.") {
		t.Errorf("dry run: %v\n%s", out, text)
	}
	if uploadPosts(h) != 0 || len(h.gl.Uploads(alpha)) != 0 {
		t.Errorf("a dry run uploaded: %d request(s)", uploadPosts(h))
	}

	key := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(key, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text := h.fails("upload_file", map[string]any{"project": alpha, "path": key}, "invalid"); strings.Contains(text, "text/") {
		t.Errorf("the refusal says what the file holds: %s", text)
	}
	if n := writesSent(h); n != 0 {
		t.Errorf("a refused file still made %d write(s)", n)
	}
}

// upload_file reads only from the directories GITLAB_MCP_UPLOAD_DIRS
// names; unset, it refuses and says to set it.
func TestUploadFileReadsOnlyFromTheSettingsDirectories(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	path, _ := pngFile(t, dir, "shot.png")
	h.ok("upload_file", map[string]any{"project": alpha, "path": path})
	// Outside them, the refusal names the setting and not the directories.
	outside, _ := pngFile(t, t.TempDir(), "elsewhere.png")
	text := h.fails("upload_file", map[string]any{"project": alpha, "path": outside}, "blocked")
	if !strings.Contains(text, "outside every directory "+config.EnvUploadDirs+" names") || strings.Contains(text, dir) {
		t.Errorf("outside: %s", text)
	}

	h = newHarness(t, harnessOptions{})
	text = h.fails("upload_file", map[string]any{"project": alpha, "path": path}, "blocked")
	if !strings.Contains(text, config.EnvUploadDirs+" names, and it is not set") || writesSent(h) != 0 {
		t.Errorf("refusal: %s; %d write(s)", text, writesSent(h))
	}
}

// The allow-list is held before anything on this machine is read: a
// call aimed outside it learns nothing about the path, not even that
// nothing is there.
func TestUploadFileIsHeldToTheAllowList(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{WriteNamespaces: []string{gitlabtest.GroupSub}})
	path, _ := pngFile(t, dir, "shot.png")
	for _, p := range []string{path, filepath.Join(dir, "missing.png"), "relative.png"} {
		text := h.fails("upload_file", map[string]any{"project": alpha, "path": p}, "blocked")
		if !strings.Contains(text, config.EnvWriteNamespaces) || strings.Contains(text, "path") {
			t.Errorf("%s: %s", p, text)
		}
	}
	if uploadPosts(h) != 0 {
		t.Fatal("an upload outside the allow-list was sent")
	}
	h.ok("upload_file", map[string]any{"project": gitlabtest.ProjectBeta, "path": path})
	if len(h.gl.Uploads(gitlabtest.ProjectBeta)) != 1 {
		t.Error("the allowed project got no upload")
	}
}

// GitLab's refusal of an upload is passed on as it is, not taken for a
// lost answer.
func TestARefusedUploadIsReportedAsGitLabSaid(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	h.gl.Inject(gitlabtest.Fault{Method: http.MethodPost, Path: "/projects/2001/uploads", Status: http.StatusBadRequest,
		Body: `{"error":"file is invalid"}`})
	path, _ := pngFile(t, dir, "shot.png")
	if text := h.fails("upload_file", map[string]any{"project": alpha, "path": path}, "invalid"); !strings.Contains(text, "file is invalid") {
		t.Errorf("refusal: %s", text)
	}
	if uploadPosts(h) != 1 {
		t.Errorf("%d upload request(s), want 1", uploadPosts(h))
	}
}

// An upload is a create: a lost answer is never sent again, and no read
// can settle it, so the result says what a repeat would leave (D-34).
func TestALostUploadIsNotSentAgain(t *testing.T) {
	for _, c := range []struct {
		name           string
		landed, stored bool
	}{
		{"landed", true, true},
		{"never arrived", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, dir := uploadHarness(t, config.Config{})
			h.gl.Inject(gitlabtest.Fault{Method: http.MethodPost, Path: "/projects/2001/uploads", AfterApply: c.landed,
				Status: http.StatusBadGateway, Body: `{"message":"502 Bad Gateway"}`})
			path, _ := pngFile(t, dir, "shot.png")
			text := h.fails("upload_file", map[string]any{"project": alpha, "path": path}, "ambiguous_outcome")
			if !strings.Contains(text, "a repeat uploads the image a second time") {
				t.Errorf("%s", text)
			}
			if uploadPosts(h) != 1 || (len(h.gl.Uploads(alpha)) == 1) != c.stored {
				t.Errorf("%d request(s), %d upload(s) stored", uploadPosts(h), len(h.gl.Uploads(alpha)))
			}
		})
	}
}

// An MP4 or a WebM goes under the extension its bytes show, which is what
// makes GitLab's Markdown play it as a video, and the result speaks of a
// video.
func TestUploadFileSendsAVideo(t *testing.T) {
	for _, c := range []struct{ file, data, name, typ string }{
		{"screen recording.mov", mp4Head, "screen_recording.mp4", "video/mp4"},
		{"review.webm", webmHead, "review.webm", "video/webm"},
	} {
		t.Run(c.typ, func(t *testing.T) {
			h, dir := uploadHarness(t, config.Config{})
			path := mediaFile(t, dir, c.file, c.data)
			text, out := h.ok("upload_file", map[string]any{"project": alpha, "path": path})
			stem := strings.TrimSuffix(c.name, filepath.Ext(c.name))
			if get(out, "filename") != c.name || get(out, "content_type") != c.typ || get(out, "size") != float64(len(c.data)) ||
				get(out, "markdown") != "!["+stem+"](/uploads/"+firstSecret+"/"+c.name+")" {
				t.Errorf("result = %v", out)
			}
			ups := h.gl.Uploads(alpha)
			if len(ups) != 1 || ups[0].Filename != c.name || ups[0].ContentType != c.typ ||
				string(ups[0].Data) != c.data || uploadPosts(h) != 1 {
				t.Errorf("GitLab received %d upload(s) in %d request(s)", len(ups), uploadPosts(h))
			}
			for _, line := range []string{
				"Video: " + c.name + ", " + c.typ + ", ",
				"Note: In this public project anyone with a video's link can open it, signed in or not.",
				"The video's metadata, such as its recording time, location or device, goes as it is in the file",
			} {
				if !strings.Contains(text, line) {
					t.Errorf("the text lacks %q:\n%s", line, text)
				}
			}

			h, dir = uploadHarness(t, config.Config{})
			path = mediaFile(t, dir, c.file, c.data)
			if _, out := h.ok("upload_file", map[string]any{"project": alpha, "path": path, "dry_run": true}); get(out, "would_send",
				"operation") != "upload the video to the project" || uploadPosts(h) != 0 {
				t.Errorf("dry run: %v", out)
			}
		})
	}
}

// A video GitLab would not play as .mp4 or .webm, and one over the cap,
// are refused before anything is sent.
func TestUploadFileRefusesOtherVideos(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	for _, c := range []struct{ name, file, data, has string }{
		{"QuickTime", "screen.mov", "\x00\x00\x00\x14ftypqt  \x00\x00\x02\x00qt  ", "or an MP4 or WebM video"},
		{"Matroska", "clip.mkv", "\x1a\x45\xdf\xa3\x8b\x42\x82\x88matroska", "or an MP4 or WebM video"},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := h.fails("upload_file", map[string]any{"project": alpha, "path": mediaFile(t, dir, c.file, c.data)}, "invalid")
			if !strings.Contains(text, c.has) {
				t.Errorf("refusal: %s", text)
			}
		})
	}
	big := mediaFile(t, dir, "long.mp4", mp4Head)
	if err := os.Truncate(big, 100<<20+1); err != nil {
		t.Fatal(err)
	}
	text := h.fails("upload_file", map[string]any{"project": alpha, "path": big}, "invalid")
	if !strings.Contains(text, "at most 10 MiB of an image and 100 MiB of a video") {
		t.Errorf("refusal: %s", text)
	}
	if n := writesSent(h); n != 0 {
		t.Errorf("a refused video still made %d write(s)", n)
	}
}

// A lost video upload is not sent again either, and says so of a video.
func TestALostVideoUploadIsNotSentAgain(t *testing.T) {
	h, dir := uploadHarness(t, config.Config{})
	h.gl.Inject(gitlabtest.Fault{Method: http.MethodPost, Path: "/projects/2001/uploads", Status: http.StatusBadGateway,
		Body: `{"message":"502 Bad Gateway"}`})
	path := mediaFile(t, dir, "clip.mp4", mp4Head)
	text := h.fails("upload_file", map[string]any{"project": alpha, "path": path}, "ambiguous_outcome")
	if !strings.Contains(text, "whether the video was uploaded") || !strings.Contains(text, "a repeat uploads the video a second time") ||
		uploadPosts(h) != 1 {
		t.Errorf("%d request(s): %s", uploadPosts(h), text)
	}
}
