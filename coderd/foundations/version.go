package foundations

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/terraform/tfparse"
)

// CheckVersionFiles reads the Terraform files of a version from the archive
// they were uploaded as. It refuses them with:
//   - VersionFilesInvalidError when the archive holds an entry whose name
//     holds ".." or is not a local path, or when the files cannot be read as
//     a Terraform module. A path in its reason is relative to the archive.
//   - VersionVariablesError when the module declares a variable.
//
// A build of a foundation is given no values for variables, and no job reads
// the files when a version is pushed.
//
// The files are unpacked into a directory of their own under cacheDir, which
// is removed again. An error of the server's own file system is not a
// refusal.
func CheckVersionFiles(ctx context.Context, logger slog.Logger, cacheDir string, file database.File) error {
	if err := checkArchiveEntries(file); err != nil {
		return err
	}

	dir, err := os.MkdirTemp(cacheDir, "foundation-version-*")
	if err != nil {
		return xerrors.Errorf("create directory for the files: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			logger.Warn(ctx, "remove directory of foundation version files", slog.F("directory", dir), slog.Error(err))
		}
	}()
	// A path in the reason of a refusal is made relative to the archive.
	inArchive := strings.NewReplacer(dir+string(filepath.Separator), "", dir, ".")

	if err := tfparse.WriteArchive(file.Data, file.Mimetype, dir); err != nil {
		if isOwnFileSystemError(err) {
			return xerrors.Errorf("unpack the files: %w", err)
		}
		return VersionFilesInvalidError{Reason: inArchive.Replace(err.Error())}
	}
	parser, diags := tfparse.New(dir, tfparse.WithLogger(logger))
	if diags.HasErrors() {
		return VersionFilesInvalidError{Reason: inArchive.Replace(diags.Error())}
	}
	variables, err := parser.TemplateVariables()
	if err != nil {
		return VersionFilesInvalidError{Reason: inArchive.Replace(err.Error())}
	}
	if len(variables) == 0 {
		return nil
	}
	names := make([]string, 0, len(variables))
	for _, variable := range variables {
		names = append(names, variable.Name)
	}
	return VersionVariablesError{Names: names}
}

// checkArchiveEntries refuses, with a VersionFilesInvalidError that names the
// entry, an archive that holds an entry whose name holds ".." or is not a
// local path.
func checkArchiveEntries(file database.File) error {
	names, err := archiveEntryNames(file)
	if err != nil {
		return VersionFilesInvalidError{Reason: "read archive: " + err.Error()}
	}
	for _, name := range names {
		if strings.Contains(name, "..") || !filepath.IsLocal(name) {
			return VersionFilesInvalidError{Reason: fmt.Sprintf("the name of the entry %q holds \"..\" or is not a local path", name)}
		}
	}
	return nil
}

// archiveEntryNames returns the names of the entries of a tar or a zip
// archive, in their order. It returns none for a file of another type.
func archiveEntryNames(file database.File) ([]string, error) {
	var names []string
	switch file.Mimetype {
	case codersdk.ContentTypeTar:
		reader := tar.NewReader(bytes.NewReader(file.Data))
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				return names, nil
			}
			if err != nil {
				return nil, err
			}
			names = append(names, header.Name)
		}
	case codersdk.ContentTypeZip:
		reader, err := zip.NewReader(bytes.NewReader(file.Data), int64(len(file.Data)))
		if err != nil {
			return nil, err
		}
		for _, entry := range reader.File {
			names = append(names, entry.Name)
		}
	}
	return names, nil
}

// isOwnFileSystemError reports whether an error of unpacking comes from the
// server's own file system: it is full, over its quota, read-only or
// failing, or no more files can be opened.
func isOwnFileSystemError(err error) bool {
	for _, errno := range []syscall.Errno{
		syscall.ENOSPC,
		syscall.EDQUOT,
		syscall.EROFS,
		syscall.EIO,
		syscall.EMFILE,
		syscall.ENFILE,
	} {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}
