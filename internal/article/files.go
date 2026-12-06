package article

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/raphi011/lectern/internal/fetch"
	"github.com/raphi011/lectern/internal/store"
)

// ImagePath is where stored images are served, followed by their name.
const ImagePath = "/img/"

// imageName is a stored image's file name: its SHA-256 and extension.
var imageName = regexp.MustCompile(`^[0-9a-f]{64}\.(jpg|png|gif|webp|avif|svg)$`)

// imageRef finds the stored images an article's markdown shows.
var imageRef = regexp.MustCompile(regexp.QuoteMeta(ImagePath) + `[0-9a-f]{64}\.(?:jpg|png|gif|webp|avif|svg)`)

// files keeps what an article stores besides its row, per user:
//
//	<dir>/<user>/html/<article>.html.gz  the fetched page, gzip-compressed
//	<dir>/<user>/img/<sha256>.<ext>      images, named by content
type files struct{ dir string }

func (f files) userDir(user uuid.UUID, kind string) string {
	return filepath.Join(f.dir, user.String(), kind)
}

// writeHTML stores the fetched page of an article.
func (f files) writeHTML(user, id uuid.UUID, page []byte) error {
	return writeAtomic(filepath.Join(f.userDir(user, "html"), id.String()+".html.gz"), func(w *os.File) error {
		gz := gzip.NewWriter(w)
		if _, err := gz.Write(page); err != nil {
			return err
		}
		return gz.Close()
	})
}

// removeHTML deletes the stored page of an article, if it has one.
func (f files) removeHTML(user, id uuid.UUID) error {
	err := os.Remove(filepath.Join(f.userDir(user, "html"), id.String()+".html.gz"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// removeImage deletes a stored image, if it is there.
func (f files) removeImage(user uuid.UUID, name string) error {
	err := os.Remove(filepath.Join(f.userDir(user, "img"), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// readHTML returns the stored page of an article, os.ErrNotExist when it
// has none.
func (f files) readHTML(user, id uuid.UUID) ([]byte, error) {
	file, err := os.Open(filepath.Join(f.userDir(user, "html"), id.String()+".html.gz"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(gz, fetch.MaxPageBytes))
}

// saveImage stores an image under its content hash and returns its name.
// The same image saved twice is stored once.
func (f files) saveImage(user uuid.UUID, contentType string, body []byte) (string, error) {
	mt, _, _ := mime.ParseMediaType(contentType)
	ext, ok := fetch.ImageTypes[mt]
	if !ok {
		return "", fmt.Errorf("article: image type %q", contentType)
	}
	sum := sha256.Sum256(body)
	name := hex.EncodeToString(sum[:]) + ext
	path := filepath.Join(f.userDir(user, "img"), name)
	if _, err := os.Stat(path); err == nil {
		return name, nil
	}
	return name, writeAtomic(path, func(w *os.File) error {
		_, err := w.Write(body)
		return err
	})
}

// writeAtomic writes a file through a temporary one in the same
// directory, so readers never see it half written.
func writeAtomic(path string, write func(*os.File) error) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := write(tmp); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ErrNoImage means the user has no stored image of that name.
var ErrNoImage = errors.New("article: no such image")

// OpenImage opens one of the user's stored images by name and returns it
// with its content type.
func (s *Service) OpenImage(sc store.Scoped, name string) (*os.File, string, error) {
	if !imageName.MatchString(name) {
		return nil, "", ErrNoImage
	}
	file, err := os.Open(filepath.Join(s.files.userDir(sc.UserID(), "img"), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", ErrNoImage
	}
	if err != nil {
		return nil, "", err
	}
	ext := name[strings.LastIndexByte(name, '.'):]
	for mt, e := range fetch.ImageTypes {
		if e == ext {
			return file, mt, nil
		}
	}
	_ = file.Close()
	return nil, "", ErrNoImage
}
