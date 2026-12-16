// Command scopecoverage builds the scoped API key coverage matrix: for every
// REST operation in the swagger document, the RBAC resource:action pairs it
// requires, whether an API key can request scopes that grant them, and
// whether the actions match the HTTP method.
//
// It has two subcommands:
//
//	scopecoverage static  -out static.json
//	scopecoverage report  -recorded-dir DIR -static static.json -out-dir DIR
//
// The recorded input comes from running the coderd test suites with
// CODER_AUTHZ_COVERAGE_DIR set, which `make scope-coverage/record` does.
// `make scope-coverage` then runs both subcommands.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scripts/scopecoverage/static"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "scopecoverage: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return xerrors.New("usage: scopecoverage <static|report> [flags]")
	}
	switch args[0] {
	case "static":
		return runStatic(args[1:])
	case "report":
		return runReport(args[1:])
	default:
		return xerrors.Errorf("unknown subcommand %q; usage: scopecoverage <static|report> [flags]", args[0])
	}
}

func runStatic(args []string) error {
	fs := flag.NewFlagSet("static", flag.ExitOnError)
	dir := fs.String("dir", ".", "repository root")
	out := fs.String("out", "", "file to write the analysis to (defaults to stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	result, err := static.Analyze(*dir, "./coderd/...", "./enterprise/...")
	if err != nil {
		return err
	}
	return writeJSON(*out, result)
}

func runReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	swagger := fs.String("swagger", "coderd/apidoc/swagger.json", "path to swagger.json")
	recordedDir := fs.String("recorded-dir", "", "directory of recordings written by tests run with CODER_AUTHZ_COVERAGE_DIR")
	staticPath := fs.String("static", "", "analysis written by the static subcommand")
	outDir := fs.String("out-dir", "", "directory to write matrix.json, report.md, and index.html to")
	commit := fs.String("commit", "unknown", "commit the inputs were produced from")
	date := fs.String("date", time.Now().UTC().Format(time.DateOnly), "report date")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *outDir == "" {
		return xerrors.New("-out-dir is required")
	}

	ops, err := loadSwagger(*swagger)
	if err != nil {
		return err
	}
	recorded, files, err := loadRecorded(*recordedDir)
	if err != nil {
		return err
	}
	var analysis *static.Result
	if *staticPath != "" {
		raw, err := os.ReadFile(*staticPath)
		if err != nil {
			return xerrors.Errorf("read static analysis: %w", err)
		}
		analysis = &static.Result{}
		if err := json.Unmarshal(raw, analysis); err != nil {
			return xerrors.Errorf("parse static analysis: %w", err)
		}
	}

	matrix := buildMatrix(ops, recorded, analysis)
	matrix.Commit = *commit
	matrix.GeneratedAt = *date
	matrix.RecordedFiles = files

	if err := os.MkdirAll(*outDir, 0o750); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(*outDir, "matrix.json"), matrix); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*outDir, "report.md"), []byte(renderMarkdown(matrix)), 0o600); err != nil {
		return err
	}
	page, err := renderHTML(matrix)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*outDir, "index.html"), page, 0o600)
}

func writeJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if path == "" {
		_, err = os.Stdout.Write(raw)
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
