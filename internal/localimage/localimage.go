// Package localimage reads an image or a video from a directory the
// person allowed in GITLAB_MCP_UPLOAD_DIRS, for upload_file to send. It
// touches no network.
//
// An upload tool is an exfiltration channel by construction: a comment
// that persuades a model to "attach" a key file would send the key. So
// four checks stand between a path and the bytes sent:
//
//  1. The path is absolute, has no ".." element, and is lexically inside
//     a directory the person allowed.
//  2. It is opened through os.Root on that directory, so neither ".."
//     nor a symbolic link can lead outside it.
//  3. It names a regular file, not a symbolic link, a directory or a
//     FIFO. That is checked before opening and again on the open file, so
//     a file swapped in between is refused.
//  4. At most MaxImageBytes of an image and MaxVideoBytes of a video are
//     read, and the bytes must sniff as PNG, JPEG, GIF, WebP, MP4 or
//     WebM, the way GitLab's Workhorse sniffs the uploads it serves. SVG
//     is text that can carry script, and is refused.
//
// The sniff keeps out what is neither an image nor a video: a key, a
// configuration file, a document. It does not prove the whole file is
// one. Bytes after a valid header go too, and a file made that way needs
// someone who can write to this machine, which an instruction planted in
// GitLab content cannot do by itself.
package localimage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/bits"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// MaxImageBytes is the largest image read: 10 MiB, a tenth of
// MaxVideoBytes. A screenshot or a mock-up is far smaller, and the whole
// image is held in memory and sent in one request that the HTTP timeout
// bounds.
const MaxImageBytes = 10 << 20

// MaxVideoBytes is the largest video read: 100 MiB, GitLab's attachment
// limit. Workhorse refuses an upload larger than the project's
// max_attachment_size megabytes, which is the instance's setting
// (lib/api/markdown_uploads.rb and Project#max_attachment_size at
// v19.4.1-ee). The setting defaults to 100
// (config/initializers/1_settings.rb at v19.4.1-ee), and gitlab.com's
// settings page lists 100 MiB. A file of exactly the limit is accepted:
// Workhorse refuses only a size over it
// (workhorse/internal/upload/destination/destination.go). A screen
// recording needs more room than a screenshot, and a larger file would
// only be refused by GitLab after it was sent.
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.4.1-ee/lib/api/markdown_uploads.rb
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.4.1-ee/config/initializers/1_settings.rb
// https://docs.gitlab.com/user/gitlab_com/
const MaxVideoBytes = 100 << 20

// format is an accepted type: the extension the name sent carries, the
// most bytes read of it, and a check of its first bytes beyond the sniff,
// if it needs one.
type format struct {
	ext   string
	max   int64
	check func(head []byte) bool
}

// formats are the types accepted, by the media type
// http.DetectContentType gives them. GitLab decides from the extension
// whether Markdown embeds an upload as an image or plays it as a video,
// and whether a private project serves it without sign-in, while
// Workhorse serves it with the type the bytes sniff as, so the two have
// to agree. GitLab's uploads page says neither. Checked by the live steps
// "an image uploads from an allowed directory", "a video uploads from an
// allowed directory" and "a WebM video uploads from an allowed
// directory".
// https://docs.gitlab.com/api/project_markdown_uploads/
//
// GitLab's Markdown plays .mp4 and .webm as a video: VideoLinkFilter
// turns an image whose source ends in an extension of
// FileTypeDetection::SAFE_VIDEO_EXT into a <video> element, and the
// upload's Markdown starts with "!" for every embeddable extension
// (lib/banzai/filter/video_link_filter.rb, playable_link_filter.rb,
// lib/gitlab/file_type_detection.rb and file_markdown_link_builder.rb at
// v19.4.1-ee). Workhorse serves video/* inline and anything it sniffs as
// application/octet-stream as an attachment
// (workhorse/internal/headers/content_headers.go), so a file sent as
// .mp4 has to sniff as video/mp4 to play: an ftyp box at offset 4 with
// an mp4 brand. http.DetectContentType calls every EBML file video/webm,
// so webm also checks the DocType.
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.4.1-ee/lib/banzai/filter/playable_link_filter.rb
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.4.1-ee/workhorse/internal/headers/content_headers.go
var formats = map[string]format{
	"image/png":  {ext: ".png", max: MaxImageBytes},
	"image/jpeg": {ext: ".jpg", max: MaxImageBytes},
	"image/gif":  {ext: ".gif", max: MaxImageBytes},
	"image/webp": {ext: ".webp", max: MaxImageBytes},
	"video/mp4":  {ext: ".mp4", max: MaxVideoBytes},
	"video/webm": {ext: ".webm", max: MaxVideoBytes, check: webm},
}

// maxStem bounds the name sent, before its extension.
const maxStem = 100

// Image is an image or a video read and checked, ready to send.
type Image struct {
	// Name is the name it is sent under: the file's base name with every
	// character but ASCII letters, digits, '.', '-' and '_' made '_', and
	// the extension of its type in place of its own. No directory goes
	// with it.
	Name string
	// Type is the media type its bytes sniff as.
	Type string
	Data []byte
}

// Noun is "image" or "video", the top-level part of its media type.
func (i Image) Noun() string {
	noun, _, _ := strings.Cut(i.Type, "/")
	return noun
}

// Kind is why a file was not read. The caller words each one and
// gives it a class: the names of the tool and the setting are its.
type Kind int

// The kinds.
const (
	// NotAbsolute: the path is relative.
	NotAbsolute Kind = iota + 1
	// DotDot: the path has a ".." element.
	DotDot
	// NoDirectories: no directory is allowed.
	NoDirectories
	// Outside: the path is in none of the allowed directories.
	Outside
	// NoDirectory: an allowed directory holding the path does not exist.
	NoDirectory
	// Missing: nothing is at the path.
	Missing
	// Escapes: a symbolic link along the path leads out of every allowed
	// directory holding it.
	Escapes
	// NotRegular: a symbolic link, a directory, a FIFO or a device;
	// Detail says which.
	NotRegular
	// Changed: the file was swapped between the check and the open.
	Changed
	// TooLarge: more than MaxImageBytes of an image, or more than
	// MaxVideoBytes of anything.
	TooLarge
	// NotImage: the bytes are not a PNG, JPEG, GIF, WebP, MP4 or WebM.
	NotImage
	// Unreadable: the operating system refused; Detail is its reason,
	// without the path.
	Unreadable
)

// Error is a refusal to read a file.
type Error struct {
	Kind   Kind
	Detail string
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("localimage: refused (kind %d): %s", e.Kind, e.Detail)
	}
	return fmt.Sprintf("localimage: refused (kind %d)", e.Kind)
}

func refuse(k Kind) *Error { return &Error{Kind: k} }

// Read reads the image or video at path, which must be absolute and inside one of
// dirs. Every refusal is an *Error, and none reads more than it has to.
func Read(path string, dirs []string) (Image, error) {
	switch {
	case !filepath.IsAbs(path):
		return Image{}, refuse(NotAbsolute)
	case slices.Contains(strings.Split(filepath.ToSlash(path), "/"), ".."):
		return Image{}, refuse(DotDot)
	case len(dirs) == 0:
		return Image{}, refuse(NoDirectories)
	}
	candidates := within(filepath.Clean(path), dirs)
	if len(candidates) == 0 {
		return Image{}, refuse(Outside)
	}
	// The widest directory first; a narrower one is tried when a link in
	// the path leads out of the wider, as an allowed directory that is
	// itself a link does.
	var f *os.File
	var size int64
	var err error
	for _, c := range candidates {
		if f, size, err = openIn(c.dir, c.rel); !is(err, Escapes) {
			break
		}
	}
	if err != nil {
		return Image{}, err
	}
	defer func() { _ = f.Close() }()
	if size > MaxVideoBytes {
		return Image{}, refuse(TooLarge)
	}

	// The type is told from the first 512 bytes, as Workhorse tells it, so
	// a file that is neither an image nor a video is refused having read
	// only those.
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Image{}, failed(err)
	}
	typ := http.DetectContentType(head[:n])
	fm, ok := formats[typ]
	if !ok || fm.check != nil && !fm.check(head[:n]) {
		return Image{}, refuse(NotImage)
	}
	if size > fm.max {
		return Image{}, refuse(TooLarge)
	}
	// The rest, into a buffer the size the file had when it was opened.
	// The limit still bounds it, since the file can grow while it is read.
	var b bytes.Buffer
	b.Grow(int(size) + bytes.MinRead)
	b.Write(head[:n])
	if _, err := b.ReadFrom(io.LimitReader(f, fm.max+1-int64(n))); err != nil {
		return Image{}, failed(err)
	}
	if int64(b.Len()) > fm.max {
		return Image{}, refuse(TooLarge)
	}
	img := Image{Type: typ, Data: b.Bytes()}
	img.Name = name(path, img.Noun(), fm.ext)
	return img, nil
}

// webm reports whether an EBML header's DocType is "webm", from the
// header's first bytes: the magic, the header's size, then its elements,
// each an id, a size and that many bytes. A Matroska file is EBML too,
// with DocType "matroska", and is not sent as .webm.
// https://www.rfc-editor.org/rfc/rfc8794#section-11.2.6
func webm(head []byte) bool {
	const docType = 0x4282
	b := head[4:]
	size, n := vint(b, false)
	if n == 0 {
		return false
	}
	b = b[n:]
	if size < uint64(len(b)) {
		b = b[:size]
	}
	for len(b) > 0 {
		id, n := vint(b, true)
		if n == 0 {
			return false
		}
		b = b[n:]
		size, n := vint(b, false)
		if n == 0 {
			return false
		}
		b = b[n:]
		if size > uint64(len(b)) {
			return false
		}
		if id == docType {
			return strings.TrimRight(string(b[:size]), "\x00") == "webm"
		}
		b = b[size:]
	}
	return false
}

// vint reads an EBML variable-length integer: the number of leading zero
// bits in its first byte says how many bytes follow. An element id keeps
// its length marker, a size does not. n is 0 when b holds no whole
// integer, or when a size is all ones, which EBML reserves for "unknown".
// https://www.rfc-editor.org/rfc/rfc8794#section-4
func vint(b []byte, keepMarker bool) (v uint64, n int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	n = bits.LeadingZeros8(b[0]) + 1
	if len(b) < n {
		return 0, 0
	}
	marker := uint64(1) << (7 * n)
	for _, c := range b[:n] {
		v = v<<8 | uint64(c)
	}
	if keepMarker {
		return v, n
	}
	if v ^= marker; v == marker-1 {
		return 0, 0
	}
	return v, n
}

// is reports a refusal of kind k.
func is(err error, k Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == k
}

// candidate is an allowed directory lexically holding the path, and the
// path relative to it.
type candidate struct{ dir, rel string }

// within lists the allowed directories lexically holding path, widest
// first: a symbolic link that stays inside a wider one stays in an
// allowed directory, where a narrower one would refuse it.
func within(path string, dirs []string) []candidate {
	var out []candidate
	for _, d := range dirs {
		if r, err := filepath.Rel(d, path); err == nil && filepath.IsLocal(r) {
			out = append(out, candidate{dir: d, rel: r})
		}
	}
	slices.SortStableFunc(out, func(a, b candidate) int { return len(a.dir) - len(b.dir) })
	return out
}

// openIn opens rel inside dir through os.Root, checked before and after
// it is opened, and gives its size when opened. Root refuses a link that
// leaves dir and every absolute link, but it opens a FIFO or a device,
// and it follows a final link even under O_NOFOLLOW. So the checks are
// Lstat before and os.SameFile after, not an open flag.
// https://pkg.go.dev/os#Root
func openIn(dir, rel string) (*os.File, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, refuse(NoDirectory)
		}
		return nil, 0, failed(err)
	}
	defer func() { _ = root.Close() }()
	before, err := root.Lstat(rel)
	if err != nil {
		return nil, 0, failed(err)
	}
	if err := regular(before); err != nil {
		return nil, 0, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, 0, failed(err)
	}
	after, err := f.Stat()
	if err != nil {
		err = failed(err)
	} else {
		err = unchanged(before, after)
	}
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, after.Size(), nil
}

// regular refuses anything but a regular file: a symbolic link, whose
// target the person may not have meant to share; a directory; a FIFO or
// a device, which a read could wait on forever.
func regular(fi fs.FileInfo) error {
	if !fi.Mode().IsRegular() {
		return &Error{Kind: NotRegular, Detail: kind(fi.Mode())}
	}
	return nil
}

// unchanged holds the open file to the one checked before it was opened,
// which was regular: a file swapped for a link or a FIFO in between is
// another file.
func unchanged(before, after fs.FileInfo) error {
	if !os.SameFile(before, after) {
		return refuse(Changed)
	}
	return nil
}

func kind(m fs.FileMode) string {
	switch {
	case m&fs.ModeSymlink != 0:
		return "a symbolic link"
	case m.IsDir():
		return "a directory"
	case m&fs.ModeNamedPipe != 0:
		return "a FIFO"
	case m&(fs.ModeDevice|fs.ModeCharDevice) != 0:
		return "a device"
	case m&fs.ModeSocket != 0:
		return "a socket"
	}
	return "something other than a file"
}

// errEscapes is the text of os.Root's refusal of a path that leads out
// of it. Go does not export the error, so it is matched by its text; a
// change there refuses the path all the same, as Unreadable.
const errEscapes = "path escapes from parent"

// failed turns the operating system's refusal into an *Error. Its
// message names the path, so only its cause is kept.
func failed(err error) *Error {
	var pe *fs.PathError
	cause := err
	if errors.As(err, &pe) {
		cause = pe.Err
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return refuse(Missing)
	case cause.Error() == errEscapes:
		return refuse(Escapes)
	}
	return &Error{Kind: Unreadable, Detail: cause.Error()}
}

// name is the name a file is sent under (Image.Name).
func name(path, noun, ext string) string {
	base := filepath.Base(path)
	stem := strings.TrimLeft(strings.TrimSuffix(base, filepath.Ext(base)), ".")
	var b strings.Builder
	for _, r := range stem {
		if b.Len() == maxStem {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return noun + ext
	}
	return b.String() + ext
}
