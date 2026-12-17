package ledger_test

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/releaser/ledger"
)

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func binaryFor(platform string) []byte {
	return []byte("coder binary of " + platform)
}

func TestHashBinaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	want := map[string]string{}
	for _, p := range ledger.Platforms {
		name := "coder_2.40.0_" + p
		if strings.HasPrefix(p, "windows_") {
			name += ".exe"
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), binaryFor(p), 0o600))
		want[p] = sha(binaryFor(p))
	}
	// Files that belong to other releases or to the slim binaries must not be
	// used.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "coder-slim_2.40.0_linux_amd64"), []byte("slim"), 0o600))

	got, err := ledger.HashBinaries(dir, "2.40.0")
	require.NoError(t, err)
	require.Equal(t, want, got)

	require.NoError(t, os.Remove(filepath.Join(dir, "coder_2.40.0_windows_arm64.exe")))
	_, err = ledger.HashBinaries(dir, "2.40.0")
	require.ErrorContains(t, err, "platform windows_arm64")
}

// archiveSource serves release assets from a folder.
type archiveSource struct {
	dir string
}

func (s archiveSource) Download(_ context.Context, _, name, dst string) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

func writeTarGz(t *testing.T, path string, files map[string][]byte) {
	t.Helper()

	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		// scripts/archive.sh archives ./* so that names start with ./.
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: "./" + name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg}))
		_, err := tw.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
}

func writeZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()

	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, data := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
}

// writeRelease writes the archives and the checksums file of a release in the
// layout of a published release. The binary of every platform is in its
// archive next to other files.
func writeRelease(t *testing.T, dir, version string) {
	t.Helper()

	var checksums strings.Builder
	for _, p := range ledger.Platforms {
		bin := "coder"
		if strings.HasPrefix(p, "windows_") {
			bin = "coder.exe"
		}
		files := map[string][]byte{
			bin:         binaryFor(p),
			"README.md": []byte("readme"),
			"LICENSE":   []byte("license"),
		}

		name := fmt.Sprintf("coder_%s_%s.zip", version, p)
		if strings.HasPrefix(p, "linux_") {
			name = fmt.Sprintf("coder_%s_%s.tar.gz", version, p)
			writeTarGz(t, filepath.Join(dir, name), files)
		} else {
			writeZip(t, filepath.Join(dir, name), files)
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		_, _ = fmt.Fprintf(&checksums, "%s  %s\n", sha(data), name)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, ledger.ChecksumsFileName(version)), []byte(checksums.String()), 0o600))
}

func TestHashReleaseArchives(t *testing.T) {
	t.Parallel()

	t.Run("HashesTheBinaryInTheArchive", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeRelease(t, dir, "2.40.0")

		got, err := ledger.HashReleaseArchives(context.Background(), archiveSource{dir}, "2.40.0")
		require.NoError(t, err)

		for _, p := range ledger.Platforms {
			// It is the hash of the binary, not the hash of the archive.
			require.Equal(t, sha(binaryFor(p)), got[p], p)
		}
	})

	t.Run("ArchiveDoesNotMatchChecksums", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeRelease(t, dir, "2.40.0")
		writeZip(t, filepath.Join(dir, "coder_2.40.0_darwin_arm64.zip"), map[string][]byte{"coder": []byte("tampered")})

		_, err := ledger.HashReleaseArchives(context.Background(), archiveSource{dir}, "2.40.0")
		require.ErrorContains(t, err, "coder_2.40.0_darwin_arm64.zip has SHA-256")
	})

	t.Run("ChecksumsWithoutArchive", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeRelease(t, dir, "2.40.0")
		path := filepath.Join(dir, ledger.ChecksumsFileName("2.40.0"))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var kept []string
		for _, l := range strings.Split(string(data), "\n") {
			if !strings.Contains(l, "linux_armv7") {
				kept = append(kept, l)
			}
		}
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(kept, "\n")), 0o600))

		_, err = ledger.HashReleaseArchives(context.Background(), archiveSource{dir}, "2.40.0")
		require.ErrorContains(t, err, "has no entry for coder_2.40.0_linux_armv7.tar.gz")
	})

	t.Run("ArchiveWithoutBinary", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeRelease(t, dir, "2.40.0")
		// Replace an archive with one that has no coder binary and fix the
		// checksums file, so that only the missing binary is wrong.
		name := "coder_2.40.0_linux_arm64.tar.gz"
		writeTarGz(t, filepath.Join(dir, name), map[string][]byte{"README.md": []byte("readme")})
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		path := filepath.Join(dir, ledger.ChecksumsFileName("2.40.0"))
		sums, err := os.ReadFile(path)
		require.NoError(t, err)
		var fixed []string
		for _, l := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
			if strings.HasSuffix(l, name) {
				l = sha(data) + "  " + name
			}
			fixed = append(fixed, l)
		}
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(fixed, "\n")+"\n"), 0o600))

		_, err = ledger.HashReleaseArchives(context.Background(), archiveSource{dir}, "2.40.0")
		require.ErrorContains(t, err, "no coder in the archive")
	})
}
