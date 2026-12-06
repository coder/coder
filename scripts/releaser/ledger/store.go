package ledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/xerrors"
)

// ErrConflict is returned by Store.Write when the file changed since it was
// read.
var ErrConflict = xerrors.New("file was modified since it was read")

// Store reads and writes the ledger files of one location.
type Store interface {
	// Read returns the content of a file and the token that Write needs to
	// replace it. A file that does not exist has no content and a token that
	// only allows to create it.
	Read(ctx context.Context, name string) (data []byte, token string, err error)
	// Write replaces a file. It fails with ErrConflict when the file changed
	// since the token was read, so that two writers cannot overwrite each
	// other.
	Write(ctx context.Context, name string, data []byte, token string) error
}

// NewStore returns a store for a location. A location that starts with gs://
// is a Google Cloud Storage bucket with an optional path. Any other location
// is a local directory.
func NewStore(location string) (Store, error) {
	if location == "" {
		return nil, xerrors.New("location is empty")
	}
	if rest, ok := strings.CutPrefix(location, "gs://"); ok {
		rest = strings.TrimSuffix(rest, "/")
		if rest == "" {
			return nil, xerrors.Errorf("location %q has no bucket", location)
		}
		return &gcsStore{base: "gs://" + rest}, nil
	}
	return &dirStore{dir: location}, nil
}

// dirStore keeps the files in a local directory.
type dirStore struct {
	dir string
}

func (s *dirStore) Read(_ context.Context, name string) ([]byte, string, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", xerrors.Errorf("read %s: %w", name, err)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func (s *dirStore) Write(ctx context.Context, name string, data []byte, token string) error {
	_, current, err := s.Read(ctx, name)
	if err != nil {
		return err
	}
	if current != token {
		return xerrors.Errorf("write %s: %w", name, ErrConflict)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return xerrors.Errorf("create %s: %w", s.dir, err)
	}
	// Write a temporary file first, so that a reader never sees a partial
	// file.
	tmp, err := os.CreateTemp(s.dir, name+".*.tmp")
	if err != nil {
		return xerrors.Errorf("write %s: %w", name, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return xerrors.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return xerrors.Errorf("write %s: %w", name, err)
	}
	//nolint:gosec // The ledger is public, so the file is world readable.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return xerrors.Errorf("write %s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.dir, name)); err != nil {
		return xerrors.Errorf("write %s: %w", name, err)
	}
	return nil
}

var generationRe = regexp.MustCompile(`(?m)^\s*Generation:\s*(\d+)\s*$`)

// gcsStore keeps the files in a Google Cloud Storage bucket. It uses gsutil
// the same way the release workflow updates the Helm index: the generation of
// the object is its token, and an upload only succeeds while the object still
// has that generation.
type gcsStore struct {
	// base is the URL of the folder, without a trailing slash.
	base string
}

func (s *gcsStore) url(name string) string {
	return s.base + "/" + name
}

func (s *gcsStore) Read(ctx context.Context, name string) ([]byte, string, error) {
	url := s.url(name)

	stat, err := gsutil(ctx, "stat", url)
	if err != nil {
		// gsutil exits with an error and this message for a missing object.
		// Generation 0 allows to create the object and nothing else.
		if strings.Contains(err.Error(), "No URLs matched") {
			return nil, "0", nil
		}
		return nil, "", xerrors.Errorf("stat %s: %w", url, err)
	}
	m := generationRe.FindSubmatch(stat)
	if m == nil {
		return nil, "", xerrors.Errorf("stat %s: no generation in the output", url)
	}
	generation := string(m[1])

	// Read the generation that was found, so that the content and the token
	// belong together even if the object is replaced in between.
	data, err := gsutil(ctx, "cat", url+"#"+generation)
	if err != nil {
		return nil, "", xerrors.Errorf("read %s: %w", url, err)
	}
	return data, generation, nil
}

func (s *gcsStore) Write(ctx context.Context, name string, data []byte, token string) error {
	url := s.url(name)

	// Upload from a file, like the Helm index upload in the release workflow.
	tmp, err := os.CreateTemp("", "ledger-*.json")
	if err != nil {
		return xerrors.Errorf("write %s: %w", url, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return xerrors.Errorf("write %s: %w", url, err)
	}
	if err := tmp.Close(); err != nil {
		return xerrors.Errorf("write %s: %w", url, err)
	}

	_, err = gsutil(ctx,
		"-h", "Cache-Control:no-cache,max-age=0",
		"-h", "Content-Type:application/json",
		"-h", "x-goog-if-generation-match:"+token,
		"cp", tmp.Name(), url,
	)
	if err != nil {
		// The precondition failed when somebody else wrote the object.
		if strings.Contains(err.Error(), "412") || strings.Contains(err.Error(), "conditionNotMet") {
			return xerrors.Errorf("write %s: %w", url, ErrConflict)
		}
		return xerrors.Errorf("write %s: %w", url, err)
	}
	return nil
}

// gsutil runs gsutil and returns its standard output. The error contains the
// standard error output.
func gsutil(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gsutil", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, xerrors.Errorf("gsutil %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
