package main

import (
	"strings"
	"testing"
)

// parseTags parses tag names into versions, keeping their order.
func parseTags(t *testing.T, names ...string) []version {
	t.Helper()
	tags := make([]version, 0, len(names))
	for _, name := range names {
		v, ok := parseVersion(name)
		if !ok {
			t.Fatalf("invalid tag %q in test data", name)
		}
		tags = append(tags, v)
	}
	return tags
}

func TestParseCandidateRequest(t *testing.T) {
	t.Parallel()

	const commit = "4f1c2ab9e0d34f1c2ab9e0d34f1c2ab9e0d34f1c"

	tests := []struct {
		name    string
		version string
		commit  string
		wantErr bool
	}{
		{name: "valid", version: "v2.41.0", commit: commit},
		{name: "version with candidate suffix", version: "v2.41.0-rc.1", commit: commit, wantErr: true},
		{name: "version without v", version: "2.41.0", commit: commit, wantErr: true},
		{name: "version without patch", version: "v2.41", commit: commit, wantErr: true},
		{name: "version with leading zero", version: "v2.041.0", commit: commit, wantErr: true},
		{name: "abbreviated commit", version: "v2.41.0", commit: commit[:12], wantErr: true},
		{name: "uppercase commit", version: "v2.41.0", commit: "4F1C2AB9E0D34F1C2AB9E0D34F1C2AB9E0D34F1C", wantErr: true},
		{name: "branch instead of commit", version: "v2.41.0", commit: "release/2.41", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseCandidateRequest(tt.version, tt.commit)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseCandidateRequest(%q, %q) = %+v, want error", tt.version, tt.commit, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCandidateRequest(%q, %q) error: %v", tt.version, tt.commit, err)
			}
			want := candidateRequest{Version: version{2, 41, 0, ""}, Commit: commit}
			if got != want {
				t.Fatalf("parseCandidateRequest(%q, %q) = %+v, want %+v", tt.version, tt.commit, got, want)
			}
		})
	}
}

func TestNextCandidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		tags    []string
		want    string
		wantErr bool
	}{
		{name: "first candidate", tags: []string{"v2.40.0", "v2.40.1"}, want: "v2.41.0-rc.0"},
		{name: "after existing candidates", tags: []string{"v2.41.0-rc.1", "v2.41.0-rc.0"}, want: "v2.41.0-rc.2"},
		{name: "after a gap", tags: []string{"v2.41.0-rc.0", "v2.41.0-rc.2"}, want: "v2.41.0-rc.3"},
		{name: "numbers compare numerically", tags: []string{"v2.41.0-rc.9", "v2.41.0-rc.10"}, want: "v2.41.0-rc.11"},
		{name: "candidates of other versions", tags: []string{"v2.41.1-rc.4", "v2.40.0-rc.7", "v2.41.0-beta.5"}, want: "v2.41.0-rc.0"},
		{name: "already released", tags: []string{"v2.41.0", "v2.41.0-rc.1", "v2.41.0-rc.0"}, wantErr: true},
	}

	release := version{2, 41, 0, ""}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := nextCandidate(release, parseTags(t, tt.tags...))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("nextCandidate() = %s, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("nextCandidate() error: %v", err)
			}
			if got.String() != tt.want {
				t.Fatalf("nextCandidate() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestParsePromotionRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		version   string
		candidate string
		channel   string
		wantErr   bool
	}{
		{name: "mainline", version: "v2.41.0", candidate: "v2.41.0-rc.1", channel: "mainline"},
		{name: "stable", version: "v2.41.0", candidate: "v2.41.0-rc.1", channel: "stable"},
		{name: "version with suffix", version: "v2.41.0-rc.1", candidate: "v2.41.0-rc.1", channel: "mainline", wantErr: true},
		{name: "candidate of another patch", version: "v2.41.0", candidate: "v2.41.1-rc.1", channel: "mainline", wantErr: true},
		{name: "candidate of another minor", version: "v2.41.0", candidate: "v2.40.0-rc.1", channel: "mainline", wantErr: true},
		{name: "candidate without suffix", version: "v2.41.0", candidate: "v2.41.0", channel: "mainline", wantErr: true},
		{name: "candidate without number", version: "v2.41.0", candidate: "v2.41.0-rc.x", channel: "mainline", wantErr: true},
		{name: "candidate with padded number", version: "v2.41.0", candidate: "v2.41.0-rc.01", channel: "mainline", wantErr: true},
		{name: "other prerelease", version: "v2.41.0", candidate: "v2.41.0-beta.1", channel: "mainline", wantErr: true},
		{name: "rc channel", version: "v2.41.0", candidate: "v2.41.0-rc.1", channel: "rc", wantErr: true},
		{name: "channel in another case", version: "v2.41.0", candidate: "v2.41.0-rc.1", channel: "Stable", wantErr: true},
		{name: "empty channel", version: "v2.41.0", candidate: "v2.41.0-rc.1", channel: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parsePromotionRequest(tt.version, tt.candidate, tt.channel)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parsePromotionRequest(%q, %q, %q) = %+v, want error", tt.version, tt.candidate, tt.channel, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parsePromotionRequest(%q, %q, %q) error: %v", tt.version, tt.candidate, tt.channel, err)
			}
			want := promotionRequest{
				Version:   version{2, 41, 0, ""},
				Candidate: version{2, 41, 0, "rc.1"},
				Channel:   tt.channel,
			}
			if got != want {
				t.Fatalf("parsePromotionRequest(%q, %q, %q) = %+v, want %+v", tt.version, tt.candidate, tt.channel, got, want)
			}
		})
	}
}

func TestCheckPromotable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		candidate string
		tags      []string
		wantErr   string // Part of the error, "" when promotable.
	}{
		{name: "highest candidate", candidate: "v2.41.0-rc.1", tags: []string{"v2.41.0-rc.1", "v2.41.0-rc.0", "v2.40.0"}},
		{name: "only candidate", candidate: "v2.41.0-rc.0", tags: []string{"v2.41.0-rc.0"}},
		{name: "stale candidate", candidate: "v2.41.0-rc.0", tags: []string{"v2.41.0-rc.1", "v2.41.0-rc.0"}, wantErr: "v2.41.0-rc.1 is"},
		{name: "stale candidate compared numerically", candidate: "v2.41.0-rc.9", tags: []string{"v2.41.0-rc.9", "v2.41.0-rc.10"}, wantErr: "v2.41.0-rc.10 is"},
		{name: "missing tag", candidate: "v2.41.0-rc.2", tags: []string{"v2.41.0-rc.1", "v2.41.0-rc.0"}, wantErr: "does not exist"},
		{name: "no tags", candidate: "v2.41.0-rc.0", wantErr: "does not exist"},
		{name: "higher candidate of another version", candidate: "v2.41.0-rc.1", tags: []string{"v2.41.1-rc.5", "v2.41.0-rc.1", "v2.41.0-rc.0"}},
	}

	release := version{2, 41, 0, ""}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			candidate := parseTags(t, tt.candidate)[0]
			err := checkPromotable(release, candidate, parseTags(t, tt.tags...))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("checkPromotable(%s) error: %v", tt.candidate, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("checkPromotable(%s) error = %v, want one containing %q", tt.candidate, err, tt.wantErr)
			}
		})
	}
}

func TestCheckReleaseTag(t *testing.T) {
	t.Parallel()

	const (
		candidateCommit = "4f1c2ab9e0d34f1c2ab9e0d34f1c2ab9e0d34f1c"
		otherCommit     = "0a0b0c0d0e0f0a0b0c0d0e0f0a0b0c0d0e0f0a0b"
	)

	tests := []struct {
		name          string
		releaseCommit string
		wantTagged    bool
		wantErr       bool
	}{
		{name: "tag not created yet", releaseCommit: ""},
		{name: "tag at the candidate commit", releaseCommit: candidateCommit, wantTagged: true},
		{name: "tag at another commit", releaseCommit: otherCommit, wantErr: true},
	}

	release := version{2, 41, 0, ""}
	candidate := version{2, 41, 0, "rc.1"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tagged, err := checkReleaseTag(release, candidate, candidateCommit, tt.releaseCommit)
			if (err != nil) != tt.wantErr {
				t.Fatalf("checkReleaseTag() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tagged != tt.wantTagged {
				t.Fatalf("checkReleaseTag() = %v, want %v", tagged, tt.wantTagged)
			}
		})
	}
}

func TestSummarizeChecks(t *testing.T) {
	t.Parallel()

	success := ghCheckRun{Status: "completed", Conclusion: "success"}
	skipped := ghCheckRun{Status: "completed", Conclusion: "skipped"}
	neutral := ghCheckRun{Status: "completed", Conclusion: "neutral"}
	failure := ghCheckRun{Status: "completed", Conclusion: "failure"}
	timedOut := ghCheckRun{Status: "completed", Conclusion: "timed_out"}
	running := ghCheckRun{Status: "in_progress"}
	queued := ghCheckRun{Status: "queued"}

	tests := []struct {
		name string
		runs []ghCheckRun
		want string
	}{
		{name: "no check runs", want: "none"},
		{name: "all succeeded", runs: []ghCheckRun{success, skipped, neutral}, want: "passed"},
		{name: "one still running", runs: []ghCheckRun{success, running}, want: "pending"},
		{name: "one queued", runs: []ghCheckRun{queued, success}, want: "pending"},
		{name: "one failed", runs: []ghCheckRun{success, failure, skipped}, want: "failed"},
		{name: "one timed out", runs: []ghCheckRun{timedOut, success}, want: "failed"},
		{name: "failure outweighs pending", runs: []ghCheckRun{running, failure}, want: "failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := summarizeChecks(tt.runs); got != tt.want {
				t.Fatalf("summarizeChecks() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDescribeCandidateCommit(t *testing.T) {
	t.Parallel()

	release := version{2, 41, 0, ""}
	previous := &version{2, 41, 0, "rc.0"}

	tests := []struct {
		name     string
		previous *version
		ahead    int
		behind   int
		want     string
	}{
		{name: "first candidate", want: "first candidate of v2.41.0"},
		{name: "after the previous candidate", previous: previous, ahead: 3, want: "3 commits after v2.41.0-rc.0"},
		{name: "one commit after", previous: previous, ahead: 1, want: "1 commit after v2.41.0-rc.0"},
		{name: "same commit", previous: previous, want: "same commit as v2.41.0-rc.0"},
		{name: "before the previous candidate", previous: previous, behind: 2, want: "2 commits before v2.41.0-rc.0"},
		{name: "diverged", previous: previous, ahead: 3, behind: 2, want: "3 commits ahead of and 2 behind v2.41.0-rc.0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := describeCandidateCommit(release, tt.previous, tt.ahead, tt.behind); got != tt.want {
				t.Fatalf("describeCandidateCommit() = %q, want %q", got, tt.want)
			}
		})
	}
}
