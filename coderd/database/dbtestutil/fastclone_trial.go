package dbtestutil

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/xerrors"
)

// Temporary RC2 trial only. Never log DSNs, test names or SQL. Collect the
// marker before DROP, not by counting snapshots left over at job completion.
var trialSamples sync.Map

func observeClone(db *sql.DB, target, source string, start time.Time, elapsed time.Duration) error {
	var root, cluster string
	var oid, template, version int64
	err := db.QueryRow(`SELECT current_setting('data_directory'), current_setting('cluster_name'),
		current_setting('server_version_num')::int, d.oid, t.oid
		FROM pg_database d, pg_database t WHERE d.datname = $1 AND t.datname = $2`, target, source).Scan(&root, &cluster, &version, &oid, &template)
	if err != nil {
		return err
	}
	if cluster == "" {
		cluster = "worker-0"
	}
	base := filepath.Join(root, "base", fmt.Sprint(oid))
	marker, err := os.ReadFile(filepath.Join(base, "FC_SOURCE"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	kind := "fallback"
	if !strings.HasPrefix(source, "tpl_") {
		kind = "other"
	} else if err == nil {
		// RC2's FcSource is two native-endian uint32s.
		if len(marker) != 8 || int64(binary.NativeEndian.Uint32(marker)) != template {
			return xerrors.New("unexpected fastclone marker")
		}
		kind = "cow"
		if oid%32 == 0 {
			generation := binary.NativeEndian.Uint32(marker[4:])
			lower := filepath.Join(root, "pg_fastclone", fmt.Sprintf("template-%d-%d", template, generation), "lower")
			trialSamples.Store(target, func() error { return samplePrivateFiles(cluster, base, lower) })
		}
	}
	return trialRecord("clone %s %d %d %s %d %d\n", cluster, version, template, kind, start.UnixMicro(), elapsed.Microseconds())
}

// Estimate the private footprint before DROP. Only count numeric relation
// files also present in the seal, excluding new files and tombstones.
func samplePrivateFiles(cluster, base, lower string) error {
	files, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	var count, bytes int64
	for _, f := range files {
		name := f.Name()
		if name[0] < '0' || name[0] > '9' || !f.Type().IsRegular() {
			continue
		}
		info, err := os.Stat(filepath.Join(lower, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		count++
		bytes += info.Size()
	}
	return trialRecord("private %s %d %d\n", cluster, count, bytes)
}

func trialRecord(format string, args ...any) error {
	path := filepath.Join(os.Getenv("CODER_CLONE_TRIAL"), fmt.Sprintf("%d.txt", os.Getpid()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, format, args...)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
