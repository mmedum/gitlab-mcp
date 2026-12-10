package service

import (
	"context"
	"errors"

	"github.com/mmedum/gitlab-mcp/v4/internal/config"
	"github.com/mmedum/gitlab-mcp/v4/internal/gapi"
	"github.com/mmedum/gitlab-mcp/v4/internal/localimage"
	"github.com/mmedum/gitlab-mcp/v4/internal/model"
)

// Uploading an image or a video for Markdown to embed. It is a local file,
// read by internal/localimage from a directory the person named in
// GITLAB_MCP_UPLOAD_DIRS. GitLab keeps an upload whether or not anything
// links to it, so it is sent once. Listing uploads needs the Maintainer
// role and gives no link, so no read can tell whether a lost upload
// landed, and its outcome stays unknown (v19.4.1-ee).
// https://docs.gitlab.com/api/project_markdown_uploads/

// Upload is upload_file's request.
type Upload struct {
	Project string
	// Path is the file's absolute path on this machine.
	Path string
}

// UploadFile uploads a local image or video to a project and returns the
// Markdown that embeds it. The project is read and held to the write
// allow-list first, so a call aimed elsewhere reads nothing on this
// machine; then the file is read and checked, a dry run included.
func (s *Service) UploadFile(ctx context.Context, in Upload) (model.UploadWrite, error) {
	t, err := s.writeTarget(ctx, in.Project)
	if err != nil {
		return model.UploadWrite{}, err
	}
	img, err := localimage.Read(in.Path, s.cfg.UploadDirs)
	if err != nil {
		return model.UploadWrite{}, imageRefused(err)
	}
	requires := t.project.EnforceAuthChecksOnUploads
	noun := img.Noun()
	reach, note := linkReach(t.ref.Visibility, requires, noun)
	notes := []string{note, maintainersNote, metadataNote(img.Type, noun)}
	out := model.UploadWrite{Outcome: "uploaded", Write: model.Write{Target: t.ref, Notes: notes}, Filename: img.Name,
		ContentType: img.Type, Size: len(img.Data), MediaRequiresSignIn: requires, LinkOpensFor: reach}
	if gapi.IsDryRun(ctx) {
		out.Outcome, out.DryRun = "dry_run", true
		out.WouldSend = preview("POST", "upload the "+noun+" to the project", []string{"file"})
		return out, nil
	}
	up, err := s.client.UploadFile(ctx, t.p, img.Name, img.Type, img.Data)
	if gapi.IsClass(err, gapi.ClassAmbiguousOutcome) {
		return model.UploadWrite{}, gapi.Wrap(gapi.ClassAmbiguousOutcome, err, "GitLab did not confirm whether the %s was "+
			"uploaded, and no read can tell: listing a project's uploads needs the Maintainer role and gives no link. It was not "+
			"sent again, so the outcome is unknown. Ask the person before calling again: a repeat uploads the %[1]s a second "+
			"time, and if this attempt landed, that upload stays in the project with nothing linking to it", noun)
	}
	if err != nil {
		return model.UploadWrite{}, err
	}
	out.Markdown, out.URL, out.FullPath, out.Alt, out.UploadID = up.Markdown, up.URL, up.FullPath, up.Alt, up.ID
	return out, nil
}

// Who can open an uploaded image or video by its link: GitLab serves it
// to anyone in a public project, and in a private or internal one too
// unless the project requires sign-in to view media files
// (UploadsActions#bypass_auth_checks_on_uploads? at v19.4.1-ee, which
// decides by FileTypeDetection#embeddable?, an image, video or audio
// extension). Checked for an image by the live step "an image uploads
// from an allowed directory"; a video rests on the same embeddable?
// check in the source, which no live step reads signed out.
// https://docs.gitlab.com/security/user_file_uploads/
const (
	reachAnyone  = "anyone_with_link"
	reachReaders = "project_readers"
	reachUnknown = "unknown"
)

// article puts the indefinite article before a noun Image.Noun gave.
func article(noun string) string {
	if noun == "image" {
		return "an image"
	}
	return "a " + noun
}

// imageRefused words a refusal from internal/localimage with this tool's
// and its setting's names, and gives it its class. The words name
// neither the allowed directories nor what a file holds.
func imageRefused(err error) error {
	var e *localimage.Error
	if !errors.As(err, &e) {
		return err
	}
	const nothing = "Nothing was read or sent."
	switch e.Kind {
	case localimage.NotAbsolute:
		return gapi.Errf(gapi.ClassInvalid, "path must be the file's absolute path; a relative one would be read from wherever "+
			"the server was started")
	case localimage.DotDot:
		return gapi.Errf(gapi.ClassInvalid, "path may not contain a .. element; pass the file's path as it is")
	case localimage.NoDirectories:
		return gapi.Errf(gapi.ClassBlocked, "upload_file reads only from the directories %s names, and it is not set. %s Set it "+
			"to the directory holding the file and restart the server", config.EnvUploadDirs, nothing)
	case localimage.Outside:
		return gapi.Errf(gapi.ClassBlocked, "path is outside every directory %s names. %s Save the file in one of them, or add "+
			"its directory to the setting and restart the server", config.EnvUploadDirs, nothing)
	case localimage.Escapes:
		return gapi.Errf(gapi.ClassBlocked, "path leads outside the directory it is in, through a symbolic link; upload_file "+
			"reads only inside the directories %s names. %s", config.EnvUploadDirs, nothing)
	case localimage.NoDirectory:
		return gapi.Errf(gapi.ClassNotFound, "a directory %s names does not exist", config.EnvUploadDirs)
	case localimage.Missing:
		return gapi.Errf(gapi.ClassNotFound, "there is nothing at path")
	case localimage.NotRegular:
		return gapi.Errf(gapi.ClassInvalid, "path is %s, not a regular file; pass the path of the file itself", e.Detail)
	case localimage.Changed:
		return gapi.Errf(gapi.ClassConflict, "the file at path changed while it was being opened, so what was checked is not what "+
			"would be read. %s Call again once it is settled", nothing)
	case localimage.TooLarge:
		return gapi.Errf(gapi.ClassInvalid, "the file is larger than upload_file sends: at most %d MiB of an image and %d MiB "+
			"of a video; make it smaller first", localimage.MaxImageBytes>>20, localimage.MaxVideoBytes>>20)
	case localimage.NotImage:
		return gapi.Errf(gapi.ClassInvalid, "path is not a PNG, JPEG, GIF or WebP image or an MP4 or WebM video, judged from its "+
			"bytes rather than its name; upload_file sends only those six. SVG is refused because it is text that can carry script")
	case localimage.Unreadable:
		return gapi.Errf(gapi.ClassInvalid, "path could not be read: %s", e.Detail)
	}
	return gapi.Errf(gapi.ClassUnexpected, "the file was refused for a reason this server does not word; this is a defect, "+
		"please report it")
}

// maintainersNote is who reaches an upload without its link: listing
// and downloading uploads by id needs the Maintainer role
// (lib/api/markdown_uploads.rb at v19.4.1-ee).
const maintainersNote = "The project's Maintainers can list every upload and download it by its id, without the link."

// metadataNote says what happens to the file's metadata: GitLab's
// Workhorse removes a JPEG's when it stores it, keeping its size,
// resolution and orientation, and leaves PNG, GIF, WebP, MP4 and WebM
// alone, which the upload docs do not say (workhorse/internal/upload/exif
// at v19.4.1-ee). Workhorse acts only on a name ending .jpg, .jpeg or
// .tiff, and localimage names a JPEG .jpg. Checked by the live step
// "whether GitLab removes a JPEG's metadata".
func metadataNote(contentType, noun string) string {
	if contentType == "image/jpeg" {
		return "GitLab removes a JPEG's metadata, such as EXIF location and camera details, when it stores it, keeping only " +
			"its size, resolution and orientation."
	}
	if noun == "video" {
		return "The video's metadata, such as its recording time, location or device, goes as it is in the file: GitLab " +
			"removes metadata only from a JPEG."
	}
	return "The image's metadata, such as EXIF, XMP or PNG text, goes as it is in the file: GitLab removes metadata only " +
		"from a JPEG."
}

// linkReach says who can open an uploaded image or video by its link,
// from the project's visibility and its media setting, and says it in a
// sentence about the noun.
func linkReach(visibility string, requiresSignIn *bool, noun string) (string, string) {
	switch {
	case visibility == "public":
		return reachAnyone, "In this public project anyone with " + article(noun) + "'s link can open it, signed in or not."
	case requiresSignIn == nil:
		return reachUnknown, "GitLab did not say whether this project requires sign-in to view media files; unless it does, " +
			"anyone with " + article(noun) + "'s link can open it, signed in or not."
	case !*requiresSignIn:
		return reachAnyone, "In this " + visibility + " project anyone with " + article(noun) + "'s link can open it, signed in or not: the " +
			"project does not require sign-in to view media files, so the link's random part is all that keeps it private."
	}
	return reachReaders, "Only people signed in who can see this " + visibility + " project can open " + article(noun) + " by its link: " +
		"the project requires sign-in to view media files."
}
