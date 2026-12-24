// Package upload provides multipart file upload helpers with size and MIME limits.
//
// Opt-in: import only when you need uploads. Nothing here is wired by irmik.New.
package upload

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
)

// Options configures multipart parsing and acceptance rules.
type Options struct {
	// MaxBytes is the maximum request body size (default 32 MiB).
	MaxBytes int64
	// Field is the form field name for the file (default "file").
	Field string
	// AllowedMIME lists accepted types; "image/*" accepts a group, except SVG,
	// which has to be named because it can carry scripts.
	AllowedMIME []string
	// AllowAnyMIME disables the conservative default allowlist.
	AllowAnyMIME bool
	// DestDir is where Save writes files. Required for Save / Handler.
	DestDir string
}

func (o Options) withDefaults() Options {
	if o.MaxBytes <= 0 {
		o.MaxBytes = 32 << 20
	}
	if o.Field == "" {
		o.Field = "file"
	}
	if len(o.AllowedMIME) == 0 && !o.AllowAnyMIME {
		o.AllowedMIME = []string{"image/jpeg", "image/png", "image/webp", "application/pdf"}
	}
	return o
}

// File is a successfully accepted upload.
type File struct {
	Filename    string
	Size        int64
	ContentType string
	// Path is set after Save.
	Path   string
	Header *multipart.FileHeader
}

var (
	// ErrTooLarge is returned when the upload exceeds MaxBytes.
	ErrTooLarge = errors.New("upload: file too large")
	// ErrMIMERejected is returned when the file's type is not allowed.
	ErrMIMERejected = errors.New("upload: mime type not allowed")
	// ErrInvalid is returned for a malformed form or a missing file field.
	ErrInvalid = errors.New("upload: invalid upload")
)

// Parse reads a single file from the multipart form without writing to disk.
//
// File.ContentType is checked against the content: a client cannot get HTML
// past an image allowlist by labelling it image/png.
func Parse(c *gin.Context, opts Options) (*File, error) {
	opts = opts.withDefaults()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, opts.MaxBytes)
	// Parts beyond 8 MiB go to temporary files instead of memory.
	if err := c.Request.ParseMultipartForm(min(opts.MaxBytes, 8<<20)); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, ErrTooLarge
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	fh, err := c.FormFile(opts.Field)
	if err != nil {
		return nil, fmt.Errorf("%w: form file %q: %w", ErrInvalid, opts.Field, err)
	}
	if fh.Size > opts.MaxBytes {
		return nil, ErrTooLarge
	}
	detected, err := sniffMIME(fh)
	if err != nil {
		return nil, fmt.Errorf("upload: read: %w", err)
	}
	ct, ok := contentType(fh.Header.Get("Content-Type"), detected, opts)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrMIMERejected, detected)
	}
	return &File{
		Filename:    filepath.Base(fh.Filename),
		Size:        fh.Size,
		ContentType: ct,
		Header:      fh,
	}, nil
}

// Save parses the upload and writes it under DestDir using a safe base name.
// When the name is taken, a random suffix is added; existing files are never
// replaced. File.Filename is the name on disk.
func Save(c *gin.Context, opts Options) (*File, error) {
	opts = opts.withDefaults()
	if opts.DestDir == "" {
		return nil, errors.New("upload: DestDir is required")
	}
	f, err := Parse(c, opts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.DestDir, 0o755); err != nil {
		return nil, fmt.Errorf("upload: mkdir: %w", err)
	}
	src, err := f.Header.Open()
	if err != nil {
		return nil, fmt.Errorf("upload: open: %w", err)
	}
	defer func() { _ = src.Close() }()

	// os.Root keeps the write inside DestDir whatever the client named the file.
	root, err := os.OpenRoot(opts.DestDir)
	if err != nil {
		return nil, fmt.Errorf("upload: open dir: %w", err)
	}
	defer func() { _ = root.Close() }()
	out, name, err := createUnique(root, safeName(f.Filename))
	if err != nil {
		return nil, fmt.Errorf("upload: create: %w", err)
	}
	n, err := io.Copy(out, src)
	if err = errors.Join(err, out.Close()); err != nil {
		_ = root.Remove(name)
		return nil, fmt.Errorf("upload: write: %w", err)
	}
	f.Size = n
	f.Path = filepath.Join(opts.DestDir, name)
	f.Filename = name
	return f, nil
}

func createUnique(root *os.Root, name string) (*os.File, string, error) {
	ext := filepath.Ext(name)
	candidate := name
	for range 4 {
		out, err := root.OpenFile(candidate, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
		if err == nil || !errors.Is(err, fs.ErrExist) {
			return out, candidate, err
		}
		candidate = strings.TrimSuffix(name, ext) + "-" + strings.ToLower(rand.Text()[:10]) + ext
	}
	return nil, "", fs.ErrExist
}

// Handler returns a Gin handler that saves the upload and responds with JSON
// metadata. Server-side failures are logged and answered with a generic 500.
func Handler(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		f, err := Save(c, opts)
		switch {
		case err == nil:
			c.JSON(http.StatusOK, gin.H{
				"filename":     f.Filename,
				"size":         f.Size,
				"content_type": f.ContentType,
			})
		case errors.Is(err, ErrTooLarge):
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": ErrTooLarge.Error()})
		case errors.Is(err, ErrMIMERejected):
			c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": err.Error()})
		case errors.Is(err, ErrInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"error": ErrInvalid.Error()})
		default:
			slog.Error("upload: save", "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "upload: internal error"})
		}
	}
}

const maxNameLen = 200

func safeName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return -1
		}
		return r
	}, name)
	// No hidden files (.htaccess) and no trailing dot, which Windows drops.
	name = strings.Trim(name, ". ")
	if len(name) > maxNameLen {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = strings.ToValidUTF8(name[:maxNameLen-len(ext)], "") + ext
	}
	if name == "" {
		return "upload.bin"
	}
	return name
}

const octetStream = "application/octet-stream"

// contentType picks the type to report for an upload and says whether opts
// allows it. The declared type is more precise (text/csv, .docx) but written by
// the client, so it counts only when it fits the detected one.
func contentType(declared, detected string, opts Options) (string, bool) {
	declared, detected = mediaType(declared), mediaType(detected)
	if !fits(declared, detected) {
		declared = detected
	}
	if opts.AllowAnyMIME && len(opts.AllowedMIME) == 0 {
		return declared, true
	}
	// SVG can carry scripts, so "image/*" does not include it.
	if declared == "image/svg+xml" && !slices.ContainsFunc(opts.AllowedMIME, func(a string) bool { return mediaType(a) == declared }) {
		return "", false
	}
	if mimeAllowed(declared, opts.AllowedMIME) {
		return declared, true
	}
	return detected, mimeAllowed(detected, opts.AllowedMIME)
}

// fits reports whether content that http.DetectContentType calls detected can
// really be of the declared type.
func fits(declared, detected string) bool {
	switch detected {
	case declared:
		return true
	case octetStream: // no known signature
		return declared != "" && !strings.HasPrefix(declared, "text/")
	case "text/plain": // CSV, JSON, Markdown, ...
		return strings.HasPrefix(declared, "text/") && declared != "text/html" ||
			declared == "application/json" || declared == "application/yaml" || declared == "image/svg+xml"
	case "text/xml":
		return declared == "application/xml" || strings.HasSuffix(declared, "+xml")
	case "application/zip": // Office documents, EPUB, ...
		return strings.HasPrefix(declared, "application/") && declared != octetStream
	}
	return false
}

func mediaType(ct string) string {
	ct, _, _ = strings.Cut(ct, ";")
	return strings.ToLower(strings.TrimSpace(ct))
}

func mimeAllowed(ct string, allowed []string) bool {
	for _, a := range allowed {
		a = mediaType(a)
		if a == ct {
			return true
		}
		if group, ok := strings.CutSuffix(a, "/*"); ok && strings.HasPrefix(ct, group+"/") {
			return true
		}
	}
	return false
}

func sniffMIME(fh *multipart.FileHeader) (string, error) {
	f, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 512)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return http.DetectContentType(buf[:n]), nil
}
