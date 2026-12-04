package ledger

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/xerrors"
)

// binaryName is the name of the coder binary inside a release archive.
func binaryName(platform string) string {
	if strings.HasPrefix(platform, "windows_") {
		return "coder.exe"
	}
	return "coder"
}

// buildFileName is the name of the coder binary of a platform in the build
// folder of a release.
func buildFileName(version, platform string) string {
	name := "coder_" + version + "_" + platform
	if strings.HasPrefix(platform, "windows_") {
		name += ".exe"
	}
	return name
}

// archiveFileName is the name of the release archive of a platform.
func archiveFileName(version, platform string) string {
	ext := ".zip"
	if strings.HasPrefix(platform, "linux_") {
		ext = ".tar.gz"
	}
	return "coder_" + version + "_" + platform + ext
}

// ChecksumsFileName is the name of the signed checksums file of a release.
func ChecksumsFileName(version string) string {
	return "coder_" + version + "_checksums.txt"
}

// HashBinaries returns the SHA-256 of the coder binary of every platform. The
// binaries are the files in the build folder that the release job packs into
// the release archives. Archiving does not change them, so these are the
// hashes of the coder binaries that users get from the archives.
func HashBinaries(dir, version string) (map[string]string, error) {
	hashes := make(map[string]string, len(Platforms))
	for _, p := range Platforms {
		h, err := hashFile(filepath.Join(dir, buildFileName(version, p)))
		if err != nil {
			return nil, xerrors.Errorf("platform %s: %w", p, err)
		}
		hashes[p] = h
	}
	return hashes, nil
}

// ArchiveSource downloads the assets of a published release.
type ArchiveSource interface {
	// Download saves the asset of a release to the file dst.
	Download(ctx context.Context, version, name, dst string) error
}

// HashReleaseArchives returns the SHA-256 of the coder binary of every
// platform, taken from the published release archives. It is for releases
// whose build folder is gone. Every archive is checked against the checksums
// file of the release before it is trusted.
func HashReleaseArchives(ctx context.Context, src ArchiveSource, version string) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "ledger-archives-*")
	if err != nil {
		return nil, xerrors.Errorf("create temporary folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	checksumsPath := filepath.Join(dir, ChecksumsFileName(version))
	if err := src.Download(ctx, version, ChecksumsFileName(version), checksumsPath); err != nil {
		return nil, xerrors.Errorf("download %s: %w", ChecksumsFileName(version), err)
	}
	checksums, err := parseChecksums(checksumsPath)
	if err != nil {
		return nil, err
	}

	hashes := make(map[string]string, len(Platforms))
	for _, p := range Platforms {
		name := archiveFileName(version, p)
		want, ok := checksums[name]
		if !ok {
			return nil, xerrors.Errorf("%s has no entry for %s", ChecksumsFileName(version), name)
		}

		archive := filepath.Join(dir, name)
		if err := src.Download(ctx, version, name, archive); err != nil {
			return nil, xerrors.Errorf("download %s: %w", name, err)
		}
		got, err := hashFile(archive)
		if err != nil {
			return nil, err
		}
		if got != want {
			return nil, xerrors.Errorf("%s has SHA-256 %s but %s lists %s", name, got, ChecksumsFileName(version), want)
		}
		h, err := hashBinaryInArchive(archive, binaryName(p))
		if err != nil {
			return nil, xerrors.Errorf("%s: %w", name, err)
		}
		hashes[p] = h

		// Archives are large, so do not keep them.
		if err := os.Remove(archive); err != nil {
			return nil, xerrors.Errorf("remove %s: %w", archive, err)
		}
	}
	return hashes, nil
}

// GitHubReleases downloads release assets with the gh CLI.
type GitHubReleases struct {
	// Repo is the repository in the form owner/name.
	Repo string
}

// Download implements ArchiveSource.
func (g GitHubReleases) Download(ctx context.Context, version, name, dst string) error {
	// The version is validated and the names are built from it, so no
	// arguments come from free-form input.
	//nolint:gosec
	cmd := exec.CommandContext(ctx, "gh", "release", "download", "v"+version,
		"--repo", g.Repo,
		"--pattern", name,
		"--output", dst,
		"--clobber",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return xerrors.Errorf("gh release download v%s %s: %w: %s", version, name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// parseChecksums reads a file in the format of sha256sum and returns the hash
// of every file name.
func parseChecksums(file string) (map[string]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, xerrors.Errorf("open %s: %w", file, err)
	}
	defer f.Close()

	sums := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		// A binary mode file name starts with an asterisk.
		sums[strings.TrimPrefix(fields[1], "*")] = fields[0]
	}
	if err := sc.Err(); err != nil {
		return nil, xerrors.Errorf("read %s: %w", file, err)
	}
	return sums, nil
}

func hashFile(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", xerrors.Errorf("open %s: %w", file, err)
	}
	defer f.Close()
	return hashReader(f)
}

func hashReader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", xerrors.Errorf("hash: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashBinaryInArchive returns the SHA-256 of a file in a .tar.gz or .zip
// archive without extracting it to disk.
func hashBinaryInArchive(archive, binary string) (string, error) {
	switch {
	case strings.HasSuffix(archive, ".tar.gz"):
		return hashInTarGz(archive, binary)
	case strings.HasSuffix(archive, ".zip"):
		return hashInZip(archive, binary)
	default:
		return "", xerrors.Errorf("unsupported archive format %q", archive)
	}
}

func hashInTarGz(archive, binary string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", xerrors.Errorf("open: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", xerrors.Errorf("read gzip: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return "", xerrors.Errorf("no %s in the archive", binary)
		}
		if err != nil {
			return "", xerrors.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == binary {
			return hashReader(tr)
		}
	}
}

func hashInZip(archive, binary string) (string, error) {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return "", xerrors.Errorf("read zip: %w", err)
	}
	defer zr.Close()

	for _, zf := range zr.File {
		if !zf.FileInfo().IsDir() && path.Base(zf.Name) == binary {
			return hashZipEntry(zf)
		}
	}
	return "", xerrors.Errorf("no %s in the archive", binary)
}

func hashZipEntry(zf *zip.File) (string, error) {
	rc, err := zf.Open()
	if err != nil {
		return "", xerrors.Errorf("open %s: %w", zf.Name, err)
	}
	defer rc.Close()
	return hashReader(rc)
}
