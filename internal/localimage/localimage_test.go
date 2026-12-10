package localimage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The images and videos are generated here, never copied from anywhere.

func encoded(t *testing.T, enc func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := enc(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngBytes(t *testing.T) []byte {
	return encoded(t, func(b *bytes.Buffer, m image.Image) error { return png.Encode(b, m) })
}

func jpegBytes(t *testing.T) []byte {
	return encoded(t, func(b *bytes.Buffer, m image.Image) error { return jpeg.Encode(b, m, nil) })
}

func gifBytes(t *testing.T) []byte {
	return encoded(t, func(b *bytes.Buffer, m image.Image) error { return gif.Encode(b, m, nil) })
}

// webpBytes is a lossless 1×1 WebP, written out: the standard library
// has no WebP encoder. RIFF, the size of what follows, WEBP, then one
// VP8L chunk.
var webpBytes = []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00\x2f\x00\x00\x00\x10\x07\x10\x11\x11\x88\x88\xfe\x07\x00")

// mp4Bytes is the start of an MP4: an ftyp box whose major brand is
// isom and whose compatible brands are isom and mp41, then an empty mdat
// box. Brands are what tells an MP4 from another ISO media file.
var mp4Bytes = []byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isommp41\x00\x00\x00\x08mdat")

// quickTimeBytes is the start of a QuickTime movie: an ftyp box at offset
// 4, as in an MP4, whose only brand is "qt  ".
var quickTimeBytes = []byte("\x00\x00\x00\x14ftypqt  \x00\x00\x02\x00qt  \x00\x00\x00\x08mdat")

// ebml is the start of an EBML file of a DocType: the EBML header, its
// size and its elements, then a Segment of unknown size.
func ebml(docType string) []byte {
	el := func(id string, data []byte) []byte { return append(append([]byte(id), byte(0x80|len(data))), data...) }
	var body []byte
	for _, e := range [][]byte{
		el("\x42\x86", []byte{1}), el("\x42\xf7", []byte{1}), el("\x42\xf2", []byte{4}), el("\x42\xf3", []byte{8}),
		el("\x42\x82", []byte(docType)), el("\x42\x87", []byte{4}), el("\x42\x85", []byte{2}),
	} {
		body = append(body, e...)
	}
	out := append([]byte("\x1a\x45\xdf\xa3"), byte(0x80|len(body)))
	out = append(out, body...)
	return append(out, "\x18\x53\x80\x67\x01\xff\xff\xff\xff\xff\xff\xff"...)
}

func write(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// symlink makes a link, or skips the test where the system will not let
// it, as Windows does without the right privilege.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

// kindOf is a refusal's kind, 0 for anything else.
func kindOf(err error) Kind {
	var e *Error
	if !errors.As(err, &e) {
		return 0
	}
	return e.Kind
}

func TestReadsAnImageAndNamesItByItsType(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		file, wantName, wantType string
		data                     []byte
	}{
		{"shot.png", "shot.png", "image/png", pngBytes(t)},
		{"photo.jpeg", "photo.jpg", "image/jpeg", jpegBytes(t)},
		{"anim.GIF", "anim.gif", "image/gif", gifBytes(t)},
		{"pic", "pic.webp", "image/webp", webpBytes},
		{"notes.txt", "notes.png", "image/png", pngBytes(t)},
		{"photo.backup.jpg", "photo.backup.jpg", "image/jpeg", jpegBytes(t)},
		{"my shot (1).png", "my_shot__1_.png", "image/png", pngBytes(t)},
		{"skærm.png", "sk_rm.png", "image/png", pngBytes(t)},
		{".png", "image.png", "image/png", pngBytes(t)},
		{"..hidden.gif", "hidden.gif", "image/gif", gifBytes(t)},
		{strings.Repeat("a", 120) + ".png", strings.Repeat("a", 100) + ".png", "image/png", pngBytes(t)},
		{"recording.mov", "recording.mp4", "video/mp4", mp4Bytes},
		{"clip.WEBM", "clip.webm", "video/webm", ebml("webm")},
		{"capture", "capture.webm", "video/webm", ebml("webm\x00\x00")},
		{".mp4", "video.mp4", "video/mp4", mp4Bytes},
	}
	for _, c := range cases {
		path := write(t, filepath.Join(dir, c.file), c.data)
		img, err := Read(path, []string{dir})
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if img.Name != c.wantName || img.Type != c.wantType || !bytes.Equal(img.Data, c.data) {
			t.Errorf("%s: name %q type %q, %d bytes; want %q %q, %d bytes", c.file, img.Name, img.Type, len(img.Data),
				c.wantName, c.wantType, len(c.data))
		}
	}
}

// padded writes head followed by zeros to size bytes, without holding
// them in memory.
func padded(t *testing.T, path string, head []byte, size int64) string {
	t.Helper()
	write(t, path, head)
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	return path
}

// MaxImageBytes of an image and MaxVideoBytes of a video are read
// whole, and a byte more is refused, by the size the file has when it is
// opened: a file of zeros a byte over the larger cap is refused as too
// large, not as no image, which reading it would find.
func TestTheSizeCap(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		head []byte
		size int64
		want Kind
	}{
		{"an image at its cap", pngBytes(t), MaxImageBytes, 0},
		{"an image a byte over", pngBytes(t), MaxImageBytes + 1, TooLarge},
		{"an MP4 over the image cap", mp4Bytes, MaxImageBytes + 1, 0},
		{"an MP4 at its cap", mp4Bytes, MaxVideoBytes, 0},
		{"an MP4 a byte over", mp4Bytes, MaxVideoBytes + 1, TooLarge},
		{"a WebM a byte over", ebml("webm"), MaxVideoBytes + 1, TooLarge},
		{"zeros a byte over", nil, MaxVideoBytes + 1, TooLarge},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := padded(t, filepath.Join(dir, fmt.Sprintf("file%d", i)), c.head, c.size)
			img, err := Read(path, []string{dir})
			if got := kindOf(err); got != c.want || c.want == 0 && (err != nil || int64(len(img.Data)) != c.size) {
				t.Errorf("%d bytes read, %v; want kind %d", len(img.Data), err, c.want)
			}
		})
	}
}

// Each row breaks one thing a readable image needs, and says the class
// the refusal carries.
func TestRefusals(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	png := pngBytes(t)
	good := write(t, filepath.Join(dir, "good.png"), png)
	cases := []struct {
		name string
		path func(t *testing.T) string
		dirs []string
		kind Kind
	}{
		{"a relative path", func(*testing.T) string { return "good.png" }, []string{dir}, NotAbsolute},
		{"a .. element, even one that leads back in", func(*testing.T) string {
			return filepath.Join(dir, "sub") + string(filepath.Separator) + ".." + string(filepath.Separator) + "good.png"
		}, []string{dir}, DotDot},
		{"no allowed directory", func(*testing.T) string { return good }, nil, NoDirectories},
		{"outside every allowed directory", func(t *testing.T) string {
			return write(t, filepath.Join(other, "elsewhere.png"), png)
		}, []string{dir}, Outside},
		{"nothing there", func(*testing.T) string { return filepath.Join(dir, "missing.png") }, []string{dir}, Missing},
		{"an allowed directory that is gone", func(*testing.T) string { return filepath.Join(dir, "gone", "shot.png") },
			[]string{filepath.Join(dir, "gone")}, NoDirectory},
		{"a file the account may not read", func(t *testing.T) string {
			if runtime.GOOS == "windows" || os.Getuid() == 0 {
				t.Skip("file modes do not refuse a read here")
			}
			p := write(t, filepath.Join(dir, "locked.png"), png)
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			return p
		}, []string{dir}, Unreadable},
		{"a directory", func(t *testing.T) string {
			p := filepath.Join(dir, "folder.png")
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
			return p
		}, []string{dir}, NotRegular},
		{"a FIFO", func(t *testing.T) string {
			p := filepath.Join(dir, "pipe.png")
			if err := mkfifo(p); err != nil {
				t.Skipf("no FIFOs here: %v", err)
			}
			return p
		}, []string{dir}, NotRegular},
		{"a symbolic link to an image beside it", func(t *testing.T) string {
			p := filepath.Join(dir, "link.png")
			symlink(t, good, p)
			return p
		}, []string{dir}, NotRegular},
		{"a directory link that leads outside", func(t *testing.T) string {
			write(t, filepath.Join(other, "inside", "secret.png"), png)
			p := filepath.Join(dir, "out")
			target, err := filepath.Rel(dir, filepath.Join(other, "inside"))
			if err != nil {
				t.Fatal(err)
			}
			symlink(t, target, p)
			return filepath.Join(p, "secret.png")
		}, []string{dir}, Escapes},
		{"an absolute directory link, even to inside", func(t *testing.T) string {
			write(t, filepath.Join(dir, "real", "shot.png"), png)
			p := filepath.Join(dir, "absolute")
			symlink(t, filepath.Join(dir, "real"), p)
			return filepath.Join(p, "shot.png")
		}, []string{dir}, Escapes},
		{"text", func(t *testing.T) string {
			return write(t, filepath.Join(dir, "key.png"), []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n"))
		}, []string{dir}, NotImage},
		// With its XML declaration, as drawing tools write one, an SVG
		// sniffs as XML rather than plain text.
		{"an SVG", func(t *testing.T) string {
			return write(t, filepath.Join(dir, "drawing.svg"),
				[]byte(`<?xml version="1.0" encoding="UTF-8"?><svg><script>alert(1)</script></svg>`))
		}, []string{dir}, NotImage},
		{"an empty file", func(t *testing.T) string { return write(t, filepath.Join(dir, "empty.png"), nil) }, []string{dir}, NotImage},
		{"a QuickTime movie", func(t *testing.T) string {
			return write(t, filepath.Join(dir, "screen.mov"), quickTimeBytes)
		}, []string{dir}, NotImage},
		{"a Matroska video", func(t *testing.T) string {
			return write(t, filepath.Join(dir, "clip.mkv"), ebml("matroska"))
		}, []string{dir}, NotImage},
		{"EBML cut short", func(t *testing.T) string {
			return write(t, filepath.Join(dir, "cut.webm"), ebml("webm")[:20])
		}, []string{dir}, NotImage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Read(c.path(t), c.dirs)
			if err == nil {
				t.Fatalf("read, want kind %d", c.kind)
			}
			if got := kindOf(err); got != c.kind {
				t.Errorf("kind %d, %v; want kind %d", got, err, c.kind)
			}
		})
	}
	// A file that is not a regular file says what it is.
	var e *Error
	if _, err := Read(dir, []string{filepath.Dir(dir)}); !errors.As(err, &e) || e.Detail != "a directory" {
		t.Errorf("a directory: %v", err)
	}
}

// A relative link between directories is followed while it stays inside
// an allowed directory, the widest one that holds the path: a link from
// a narrower allowed directory into a wider one is still inside.
func TestALinkThatStaysInsideIsFollowed(t *testing.T) {
	wide := t.TempDir()
	narrow := filepath.Join(wide, "narrow")
	png := pngBytes(t)
	write(t, filepath.Join(wide, "real", "shot.png"), png)
	if err := os.MkdirAll(narrow, 0o700); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join("..", "real"), filepath.Join(narrow, "link"))
	path := filepath.Join(narrow, "link", "shot.png")

	if img, err := Read(path, []string{narrow, wide}); err != nil || !bytes.Equal(img.Data, png) {
		t.Errorf("inside the wider directory: %v", err)
	}
	if _, err := Read(path, []string{narrow}); kindOf(err) != Escapes {
		t.Errorf("with only the narrower directory allowed: %v", err)
	}
}

// An allowed directory that is itself a link to elsewhere works: the
// wider allowed directory holding it refuses the link, and the path is
// opened through the narrower one instead.
func TestAnAllowedDirectoryThatIsALinkWorks(t *testing.T) {
	wide, elsewhere := t.TempDir(), t.TempDir()
	png := pngBytes(t)
	write(t, filepath.Join(elsewhere, "shot.png"), png)
	shots := filepath.Join(wide, "shots")
	symlink(t, elsewhere, shots)
	path := filepath.Join(shots, "shot.png")

	if img, err := Read(path, []string{wide, shots}); err != nil || !bytes.Equal(img.Data, png) {
		t.Errorf("both allowed: %v", err)
	}
	if _, err := Read(path, []string{wide}); kindOf(err) != Escapes {
		t.Errorf("only the wider allowed: %v", err)
	}
}

// What was opened must be what was checked: the same regular file.
func TestTheOpenFileIsTheOneChecked(t *testing.T) {
	dir := t.TempDir()
	a := write(t, filepath.Join(dir, "a.png"), pngBytes(t))
	b := write(t, filepath.Join(dir, "b.png"), pngBytes(t))
	stat := func(p string) fs.FileInfo {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	if err := unchanged(stat(a), stat(a)); err != nil {
		t.Errorf("the same file: %v", err)
	}
	if err := unchanged(stat(a), stat(b)); kindOf(err) != Changed {
		t.Errorf("another file: %v", err)
	}
}

// The DocType is found among the EBML header's elements, wherever it
// stands, and a header that cannot be read through is no WebM.
func TestWebMIsToldByItsDocType(t *testing.T) {
	magic := "\x1a\x45\xdf\xa3"
	cases := []struct {
		name string
		head string
		want bool
	}{
		{"webm", string(ebml("webm")), true},
		{"webm padded with NUL", string(ebml("webm\x00")), true},
		{"matroska", string(ebml("matroska")), false},
		{"webm first, in a two-byte size", magic + "\x40\x07" + "\x42\x82\x84webm", true},
		{"no DocType", magic + "\x84" + "\x42\x86\x81\x01", false},
		{"a header of unknown size", magic + "\xff" + "\x42\x82\x84webm", false},
		{"a DocType of unknown size", magic + "\x87" + "\x42\x82\xffwebm", false},
		{"a DocType longer than the header", magic + "\x87" + "\x42\x82\x85webm", false},
		{"an element size cut off", magic + "\x83" + "\x42\x82\x40", false},
		{"an id of a zero byte", magic + "\x84" + "\x00\x82\x84webm", false},
		{"nothing after the magic", magic, false},
		{"a size cut off", magic + "\x40", false},
		{"an id cut off", magic + "\x81\x42", false},
	}
	for _, c := range cases {
		if got := webm([]byte(c.head)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
