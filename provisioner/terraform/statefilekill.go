package terraform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/xerrors"
)

const (
	// stateFileKillInterval is how long a command that is to be killed
	// runs on at a time while its state file is not whole.
	stateFileKillInterval = 25 * time.Millisecond
	// stateFileKillSettle is the time between the stop of a command and
	// the look at its state file. A process that is stopped still ends
	// the system call it is in.
	stateFileKillSettle = 2 * time.Millisecond
	// stateFileEndSize is how many bytes of the end of a state file a look
	// reads first.
	stateFileEndSize = 64
)

var (
	errStateFileNotRegular = xerrors.New("the state file is not a regular file")
	errStateFileTooLarge   = xerrors.New("the state file is too large")
	errStateFileIncomplete = xerrors.New("the state file was incomplete when Terraform was killed")
)

// stateFileTooLargeError is errStateFileTooLarge with the limit in its
// text.
type stateFileTooLargeError struct {
	// limit is the size in bytes of the largest state file that is read.
	limit int64
}

func (e stateFileTooLargeError) Error() string {
	return fmt.Sprintf("%s: the limit is %d bytes", errStateFileTooLarge, e.limit)
}

func (stateFileTooLargeError) Unwrap() error {
	return errStateFileTooLarge
}

// stateFileKill is the kill of a command that writes a state file in place.
// Terraform writes the state file of a session that way: it cuts the file
// to no bytes and writes all of it again, after every change of a resource.
type stateFileKill struct {
	path string
	// limit is the size in bytes of the largest state file that is read.
	limit int64
	// timeout is how long the kill waits for the file to be whole.
	timeout time.Duration
	// entered is set when the kill began to wait for the file.
	entered atomic.Bool
}

// openFoundationStateFile opens the state file of a foundation session once
// and returns it with what its descriptor says of it. It returns
// errStateFileNotRegular for anything but a regular file, and does not wait
// for one.
func openFoundationStateFile(path string) (*os.File, fs.FileInfo, error) {
	file, err := openStateFile(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errStateFileNotRegular
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// readStateFile returns the content of the open state file. It reads at
// most limit bytes, and returns errStateFileTooLarge for a larger file. A
// file of the size that info gives is read into one buffer.
func readStateFile(file *os.File, info fs.FileInfo, limit int64) ([]byte, error) {
	tooLarge := stateFileTooLargeError{limit: limit}
	if info.Size() > limit {
		return nil, tooLarge
	}
	// One byte more than the size shows whether the file has grown.
	content := make([]byte, 0, info.Size()+1)
	n, err := io.ReadFull(file, content[:cap(content)])
	content = content[:n]
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return content, nil
	}
	if err != nil {
		return nil, err
	}
	// The file has grown since info was read.
	rest, err := io.ReadAll(io.LimitReader(file, limit+1-int64(n)))
	if err != nil {
		return nil, err
	}
	if int64(n+len(rest)) > limit {
		return nil, tooLarge
	}
	return append(content, rest...), nil
}

// readFoundationStateFile returns the content of the state file of a
// foundation session: of a regular file of at most limit bytes. The error
// of an absent file is fs.ErrNotExist.
func readFoundationStateFile(path string, limit int64) ([]byte, error) {
	file, info, err := openFoundationStateFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readStateFile(file, info, limit)
}

// isStateFileError reports whether the error says that the state file of a
// foundation session cannot be returned, whatever it holds.
func isStateFileError(err error) bool {
	return errors.Is(err, errStateFileNotRegular) || errors.Is(err, errStateFileTooLarge)
}

// foundationStateFileWhole reports whether the state file is as Terraform
// leaves it between two writes: absent, or a regular file that is not
// empty, ends a JSON object, is valid JSON, and has the same size and time
// after it was read as before. A file over the limit is not read and counts
// as whole, since it cannot be returned.
func foundationStateFileWhole(path string, limit int64) bool {
	file, info, err := openFoundationStateFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	defer file.Close()
	switch {
	case info.Size() == 0:
		return false
	case info.Size() > limit:
		return true
	case !stateFileEndsObject(file, info.Size()):
		return false
	}
	content, err := readStateFile(file, info, limit)
	if err != nil || !json.Valid(content) {
		return false
	}
	after, err := file.Stat()
	return err == nil && after.Size() == info.Size() && after.ModTime().Equal(info.ModTime())
}

// stateFileEndsObject reads the end of the file and reports whether its
// last byte that is not white space is "}". It reports true when the end
// holds white space only.
func stateFileEndsObject(file *os.File, size int64) bool {
	end := make([]byte, min(size, stateFileEndSize))
	_, err := file.ReadAt(end, size-int64(len(end)))
	if err != nil {
		return false
	}
	return endsObject(end)
}

// endsObject reports whether the last byte that is not white space is "}".
// It reports true for white space only.
func endsObject(end []byte) bool {
	end = bytes.TrimRight(end, " \t\r\n")
	return len(end) == 0 || end[len(end)-1] == '}'
}

// stateAfterKill reports whether the bytes of a state file that was read
// after a kill are returned as the state: they are not empty, end an
// object and are valid JSON.
func stateAfterKill(state []byte) bool {
	return len(state) > 0 && endsObject(state) && json.Valid(state)
}
