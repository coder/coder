package ledger

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/xerrors"
)

// FileName is the name of the ledger file of a channel.
func FileName(ch Channel) string {
	return string(ch) + ".json"
}

// Addition is a release that is added to the ledgers.
type Addition struct {
	// Version is the released version without a leading "v".
	Version string
	// Stable is set when the release was published as stable.
	Stable bool
	// SHA256 maps every platform to the hash of its coder binary.
	SHA256 map[string]string
}

// ParseAddition reads a release that is given as VERSION or VERSION:stable,
// for example "2.40.0" or "v2.39.5:stable". The hashes are not set.
func ParseAddition(spec string) (Addition, error) {
	version, mark, hasMark := strings.Cut(spec, ":")
	version = strings.TrimPrefix(version, "v")
	if _, err := parseVersion(version); err != nil {
		return Addition{}, err
	}
	if hasMark && mark != "stable" {
		return Addition{}, xerrors.Errorf("invalid release %q, the only mark is :stable", spec)
	}
	return Addition{Version: version, Stable: hasMark}, nil
}

// PublishOptions configures Publish.
type PublishOptions struct {
	Store Store
	// Additions are added in the order that the releases happened, because a
	// release is added to mainline only while its line is the newest.
	Additions []Addition
	// ESRLines lists the ESR lines from esr_versions.txt.
	ESRLines []string
	// Now is recorded for the changes.
	Now time.Time
	// DryRun prints what would change and writes nothing.
	DryRun bool
	// Create allows ledger files that do not exist yet. Without it, a missing
	// file is an error. A ledger that is created by a single release would
	// show that release as the latest of its channel and publish wrong data,
	// so the ledgers are created on purpose from several releases at once.
	Create bool
	// Out receives a report.
	Out io.Writer
}

// Publish adds releases to the ledgers in a store. It reads all ledgers first
// and only writes after every release was added, so a release that cannot be
// added changes nothing. The ledgers are separate files and cannot be written
// as one unit. A failed write leaves the other files updated, and repeating
// the same additions completes the update.
func Publish(ctx context.Context, o PublishOptions) error {
	if len(o.Additions) == 0 {
		return xerrors.New("no releases to add")
	}

	current := Ledgers{}
	old := make(map[Channel][]byte, len(Channels))
	tokens := make(map[Channel]string, len(Channels))
	for _, ch := range Channels {
		data, token, err := o.Store.Read(ctx, FileName(ch))
		if err != nil {
			return err
		}
		tokens[ch] = token
		if data == nil {
			if !o.Create {
				return xerrors.Errorf("%s does not exist, the ledgers must be created first", FileName(ch))
			}
			continue
		}
		f, err := Parse(ch, data)
		if err != nil {
			return err
		}
		current[ch] = f
		old[ch] = data
	}

	for _, a := range o.Additions {
		next, err := Update(current, Input{
			Version:  a.Version,
			Stable:   a.Stable,
			SHA256:   a.SHA256,
			ESRLines: o.ESRLines,
			Now:      o.Now,
		})
		if err != nil {
			return xerrors.Errorf("add release %s: %w", a.Version, err)
		}
		current = next
	}

	var errs []error
	for _, ch := range Channels {
		data, err := Marshal(current[ch])
		if err != nil {
			return err
		}
		f := current[ch]
		if bytes.Equal(data, old[ch]) {
			_, _ = fmt.Fprintf(o.Out, "%s: unchanged, latest %s\n", ch, orNone(f.Latest))
			continue
		}
		if o.DryRun {
			_, _ = fmt.Fprintf(o.Out, "%s: would change, latest %s, lines %v\n%s\n", ch, orNone(f.Latest), f.LineOrder,
				unifiedDiff(old[ch], data))
			continue
		}
		if err := o.Store.Write(ctx, FileName(ch), data, tokens[ch]); err != nil {
			errs = append(errs, err)
			continue
		}
		_, _ = fmt.Fprintf(o.Out, "%s: updated, latest %s, lines %v\n", ch, orNone(f.Latest), f.LineOrder)
	}
	return errors.Join(errs...)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// unifiedDiff returns the changes from old to updated in the unified diff
// format. It returns the updated content when diff is not available, which is
// the only use of the result: showing a person what a dry run would write.
func unifiedDiff(old, updated []byte) string {
	dir, err := os.MkdirTemp("", "ledger-diff-*")
	if err != nil {
		return string(updated)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	oldPath := filepath.Join(dir, "current")
	newPath := filepath.Join(dir, "updated")
	if os.WriteFile(oldPath, old, 0o600) != nil || os.WriteFile(newPath, updated, 0o600) != nil {
		return string(updated)
	}
	// diff exits with 1 when the files differ.
	out, err := exec.Command("diff", "-u", "--label", "current", "--label", "updated", oldPath, newPath).Output()
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 1) {
		return string(updated)
	}
	return strings.TrimRight(string(out), "\n")
}
