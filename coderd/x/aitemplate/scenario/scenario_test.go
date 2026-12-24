package scenario_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/x/aitemplate/scenario"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

var templateFiles = map[string]string{
	"main.tf": `terraform {}
`,
}

func TestScenario_ChatCallsToolAndReplies(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()

	s.Model.Next(
		scenario.CallTool("list_templates", `{}`),
		scenario.Reply("There are no templates yet."),
	)
	chat := s.StartChat(admin, "Which templates can I use?")
	s.AwaitTurnEnded(chat.ID)

	s.Assert(
		s.ChatRanTool(admin, chat.ID, "list_templates"),
		s.ChatLastReplyIs(admin, chat.ID, "There are no templates yet."),
	)

	requests := s.Model.Requests()
	require.Len(t, requests, 2, "one request for the prompt and one after the tool result")
	require.Contains(t, requests[0].Tools, "list_templates")
	require.Contains(t, requests[0].LastMessage(), "Which templates can I use?")
}

func TestScenario_ImportPassesThenFails(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles)

	s.Provisioner.Next(
		scenario.ImportPasses(),
		scenario.ImportFails(`Unsupported argument "imge"`),
	)

	passed := s.ImportVersion(admin, template.ID, templateFiles)
	s.Await(s.VersionJobIs(passed.ID, codersdk.ProvisionerJobSucceeded))

	failed := s.ImportVersion(admin, template.ID, templateFiles)
	s.Await(s.VersionJobFailedWith(failed.ID, `Unsupported argument "imge"`))

	jobs := s.Provisioner.Jobs()
	require.Len(t, jobs, 3, "the template's first version and the two imports")
	require.Equal(t, passed.ID.String(), jobs[1].VersionID)
	require.Equal(t, template.ID.String(), jobs[1].TemplateID)
	require.Equal(t, failed.ID.String(), jobs[2].VersionID)
	require.Equal(t, templateFiles, tarFiles(t, jobs[2].Archive),
		"the provisioner receives the files that were uploaded")
}

func TestScenario_HeldImportStaysRunningUntilReleased(t *testing.T) {
	t.Parallel()

	s := scenario.New(t)
	admin := s.TemplateAdmin()
	template := s.Template(admin, templateFiles)

	held := s.Provisioner.HoldNext()
	version := s.ImportVersion(admin, template.ID, templateFiles)

	ctx := testutil.Context(t, testutil.WaitLong)
	testutil.TryReceive(ctx, t, held.Taken())
	s.Assert(s.VersionJobIs(version.ID, codersdk.ProvisionerJobRunning))

	held.Release()
	s.Await(s.VersionJobIs(version.ID, codersdk.ProvisionerJobSucceeded))
}

func TestScenario_ChatDaemonUsesTheChatClock(t *testing.T) {
	t.Parallel()

	clock := quartz.NewMock(t)
	trap := clock.Trap().NewTicker("chatworker", "acquisition")
	defer trap.Close()

	scenario.New(t, func(opts *coderdtest.Options) {
		opts.ChatClock = clock
	})

	ctx := testutil.Context(t, testutil.WaitLong)
	trap.MustWait(ctx).MustRelease(ctx)
}

func TestRecorder_TimelineKeepsOrderAndSource(t *testing.T) {
	t.Parallel()

	rec := scenario.NewRecorder()
	rec.Record("test", "started chat %d", 1)
	rec.Record("model", "answer: reply done")

	events := rec.Events()
	require.Len(t, events, 2)
	require.Equal(t, "test", events[0].Source)
	require.Equal(t, "started chat 1", events[0].Text)
	require.Equal(t, "model", events[1].Source)
	require.LessOrEqual(t, events[0].At, events[1].At)

	timeline := rec.String()
	require.Regexp(t, `(?m)^\s+\d+\.\d{3}s  test\s+started chat 1$`, timeline)
	require.Regexp(t, `(?m)^\s+\d+\.\d{3}s  model\s+answer: reply done$`, timeline)
}

func tarFiles(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		require.NoError(t, err)
		if header.Typeflag != tar.TypeReg {
			continue
		}
		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		files[header.Name] = string(content)
	}
}
