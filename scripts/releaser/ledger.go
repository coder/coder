package main

import (
	"os"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scripts/releaser/ledger"
	"github.com/coder/serpent"
)

// defaultESRVersionsRef is where the ESR lines are read from. The release job
// runs on the release branch of the line, which can be behind main, and main
// is the source of truth for the ESR lines.
const defaultESRVersionsRef = "origin/main"

// ledgerCommand adds releases to the release channel ledgers. The dry-run
// option of the root command applies to it.
func ledgerCommand(dryRun *bool) *serpent.Command {
	var (
		releases    []string
		binariesDir string
		fromGitHub  bool
		location    string
		esrFile     string
		esrRef      string
		create      bool
	)

	return &serpent.Command{
		Use:   "ledger",
		Short: "Add releases to the release channel ledgers.",
		Long: "Add releases to the mainline, stable and esr ledgers that are " +
			"published for external clients, and publish the changed " +
			"ledgers.\n\n" +
			"The release job adds the release that it just published, with " +
			"the binaries of its build folder:\n\n" +
			"  releaser ledger --release 2.40.0 --binaries-dir build \\\n" +
			"    --location gs://BUCKET/channels/v1\n\n" +
			"Use :stable for a release that was published as stable. To " +
			"add a release again or to create the ledgers, take the " +
			"binaries from the published release archives instead, and " +
			"list the releases in the order they happened:\n\n" +
			"  releaser ledger --dry-run --create --from-github-release \\\n" +
			"    --release 2.39.5 --release 2.40.0 --location ./channels\n\n" +
			"See \"Release channel ledgers\" in CONTRIBUTING.md for what the " +
			"ledgers contain.",
		Options: serpent.OptionSet{
			{
				Name:        "release",
				Flag:        "release",
				Description: "Release to add as VERSION or VERSION:stable. Repeat the flag to add several releases, in the order they happened.",
				Value:       serpent.StringArrayOf(&releases),
			},
			{
				Name:        "binaries-dir",
				Flag:        "binaries-dir",
				Description: "Folder with the built coder binaries of the release, usually build. Allows one release.",
				Value:       serpent.StringOf(&binariesDir),
			},
			{
				Name:        "from-github-release",
				Flag:        "from-github-release",
				Description: "Take the binaries from the published release archives instead. Needs the gh CLI. Every archive is checked against the checksums file of the release.",
				Value:       serpent.BoolOf(&fromGitHub),
			},
			{
				Name:        "location",
				Flag:        "location",
				Description: "Where the ledgers are published: gs://BUCKET/PATH or a local folder.",
				Value:       serpent.StringOf(&location),
			},
			{
				Name:        "esr-versions-file",
				Flag:        "esr-versions-file",
				Description: "File with the ESR lines. Overrides --esr-versions-ref.",
				Value:       serpent.StringOf(&esrFile),
			},
			{
				Name:        "esr-versions-ref",
				Flag:        "esr-versions-ref",
				Description: "Git ref to read " + esrVersionsFile + " from.",
				Default:     defaultESRVersionsRef,
				Value:       serpent.StringOf(&esrRef),
			},
			{
				Name:        "create",
				Flag:        "create",
				Description: "Create ledger files that do not exist. Without it a missing ledger is an error, because a ledger that holds one release would show it as the latest of its channel.",
				Value:       serpent.BoolOf(&create),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()

			if location == "" {
				return xerrors.New("--location is required")
			}
			if len(releases) == 0 {
				return xerrors.New("--release is required")
			}
			if (binariesDir != "") == fromGitHub {
				return xerrors.New("set exactly one of --binaries-dir and --from-github-release")
			}
			if binariesDir != "" && len(releases) != 1 {
				return xerrors.New("--binaries-dir holds the binaries of one release, so it allows one --release")
			}

			esrLines, err := readESRLines(esrFile, esrRef)
			if err != nil {
				return err
			}
			store, err := ledger.NewStore(location)
			if err != nil {
				return err
			}

			additions := make([]ledger.Addition, 0, len(releases))
			for _, spec := range releases {
				a, err := ledger.ParseAddition(spec)
				if err != nil {
					return err
				}
				if binariesDir != "" {
					a.SHA256, err = ledger.HashBinaries(binariesDir, a.Version)
				} else {
					infof(inv.Stderr, "Hashing the binaries of the v%s release archives...", a.Version)
					a.SHA256, err = ledger.HashReleaseArchives(ctx, ledger.GitHubReleases{Repo: owner + "/" + repo}, a.Version)
				}
				if err != nil {
					return xerrors.Errorf("release %s: %w", a.Version, err)
				}
				additions = append(additions, a)
			}

			return ledger.Publish(ctx, ledger.PublishOptions{
				Store:     store,
				Additions: additions,
				ESRLines:  esrLines,
				Now:       time.Now(),
				DryRun:    *dryRun,
				Create:    create,
				Out:       inv.Stdout,
			})
		},
	}
}

// readESRLines returns the ESR lines from a file, or from the file in the
// repository at a git ref when no file is given.
func readESRLines(file, ref string) ([]string, error) {
	var content, source string
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, xerrors.Errorf("read ESR lines: %w", err)
		}
		content, source = string(b), file
	} else {
		source = ref + ":" + esrVersionsFile
		out, err := gitOutput("show", source)
		if err != nil {
			return nil, xerrors.Errorf("read ESR lines from %s: %w", source, err)
		}
		content = out
	}

	lines := ledger.ParseESRLines(content)
	// An empty list would retire every ESR line, so it is more likely a
	// mistake than a decision.
	if len(lines) == 0 {
		return nil, xerrors.Errorf("no ESR lines in %s", source)
	}
	return lines, nil
}
