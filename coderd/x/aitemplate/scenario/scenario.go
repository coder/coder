// Package scenario runs a whole coderd in a test, with a scripted model
// provider and a fake Terraform provisioner in place of the two outside
// systems. A test seeds users and templates, scripts the model and the
// provisioner, acts as a user, then checks the result with conditions. Every
// fake writes to one timeline, which is printed when the test fails.
package scenario

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const recordTest = "test"

// turnTimeout is how long a scripted turn may take. Under the race detector
// one model step takes several seconds, and a turn has several steps, so the
// usual test timeouts are too short. The limit only matters when a turn
// never ends.
const turnTimeout = 3 * time.Minute

// Scenario is one running coderd with its fakes.
type Scenario struct {
	t testing.TB

	Recorder    *Recorder
	Model       *Model
	Provisioner *Provisioner
	Auditor     *audit.MockAuditor

	API   *coderd.API
	Owner *User
	OrgID uuid.UUID

	chatModel codersdk.ChatModel
	// db is the store without permission checks, as the telemetry reporter
	// of a real server receives it.
	db database.Store
}

// User is a signed-in user of the scenario's coderd.
type User struct {
	codersdk.User
	Client *codersdk.Client
	Chats  *codersdk.ExperimentalClient
}

// New starts coderd, the scripted model and the fake provisioner, and makes
// the scripted model the default chat model. The template writing experiment
// is on. Options are changed with mutators before the server starts.
func New(t testing.TB, mutators ...func(*coderdtest.Options)) *Scenario {
	t.Helper()

	rec := NewRecorder()
	// Registered first so it runs last, after every fake has stopped.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("scenario timeline:\n%s", rec.String())
		}
	})

	auditor := audit.NewMock()
	opts := &coderdtest.Options{
		DeploymentValues: coderdtest.DeploymentValues(t, func(values *codersdk.DeploymentValues) {
			values.Experiments = []string{string(codersdk.ExperimentAITemplateWriting)}
		}),
		Auditor: auditor,
	}
	for _, mutate := range mutators {
		mutate(opts)
	}
	// The built-in test daemon serves the echo provisioner. The scenario
	// registers its own daemon for Terraform jobs instead.
	opts.IncludeProvisionerDaemon = false
	if opts.Database == nil {
		opts.Database, opts.ReplicaSyncPubsub = dbtestutil.NewDB(t, dbtestutil.WithLazyPubsub())
	}
	// The server puts its permission checks around the store it is given.
	rawDB := opts.Database

	client, _, api := coderdtest.NewWithAPI(t, opts)
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	first := coderdtest.CreateFirstUser(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)
	ownerUser, err := client.User(ctx, codersdk.Me)
	require.NoError(t, err)

	s := &Scenario{
		t:        t,
		Recorder: rec,
		Auditor:  auditor,
		API:      api,
		db:       rawDB,
		OrgID:    first.OrganizationID,
		Owner: &User{
			User:   ownerUser,
			Client: client,
			Chats:  codersdk.NewExperimentalClient(client),
		},
	}
	s.Provisioner = startProvisioner(t, api, rec)
	s.Model = startModel(t, rec)
	s.chatModel = coderdtest.CreateOpenAICompatChatModel(t, s.Owner.Chats, s.Model.URL)
	return s
}

// For returns the same scenario for use in a subtest, so that a failed check
// fails the subtest and not its parent.
func (s *Scenario) For(t testing.TB) *Scenario {
	sub := *s
	sub.t = t
	return &sub
}

// User creates a member of the scenario's organization with the given roles.
func (s *Scenario) User(roles ...rbac.RoleIdentifier) *User {
	s.t.Helper()
	client, user := coderdtest.CreateAnotherUser(s.t, s.Owner.Client, s.OrgID, roles...)
	s.Recorder.Record(recordTest, "user %s created", user.Username)
	return &User{
		User:   user,
		Client: client,
		Chats:  codersdk.NewExperimentalClient(client),
	}
}

// TemplateAdmin creates a user who can manage every template.
func (s *Scenario) TemplateAdmin() *User {
	s.t.Helper()
	return s.User(rbac.RoleTemplateAdmin())
}

// RemoveRoles takes every site-wide role away from the user. The user stays
// a member of the organization and keeps the same session.
func (s *Scenario) RemoveRoles(u *User) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	_, err := s.Owner.Client.UpdateUserRoles(ctx, u.ID.String(), codersdk.UpdateRoles{Roles: []string{}})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s lost every site-wide role", u.Username)
}

// Counter returns the value of one of the server's Prometheus counters. A
// counter that was never incremented does not exist yet and reads as zero.
func (s *Scenario) Counter(name string, labels prometheus.Labels) int {
	s.t.Helper()
	metric := s.metric(name, labels)
	if metric == nil {
		return 0
	}
	return int(metric.GetCounter().GetValue())
}

// HistogramCount returns how many values one of the server's Prometheus
// histograms has observed.
func (s *Scenario) HistogramCount(name string, labels prometheus.Labels) int {
	s.t.Helper()
	metric := s.metric(name, labels)
	if metric == nil {
		return 0
	}
	// #nosec G115 -- A test observes a handful of values.
	return int(metric.GetHistogram().GetSampleCount())
}

func (s *Scenario) metric(name string, labels prometheus.Labels) *dto.Metric {
	s.t.Helper()
	return promhelp.MetricValue(s.t, s.API.PrometheusRegistry, name, labels)
}

// TelemetryReport is one usage report as the telemetry server receives it.
type TelemetryReport struct {
	// Raw is the request body, for checks on what the report must not hold.
	Raw      []byte
	Snapshot telemetry.Snapshot
}

// TelemetryReport starts a telemetry reporter on the scenario's database and
// returns the first report it sends. The scenario's coderd itself runs with
// telemetry off, as every test server does.
func (s *Scenario) TelemetryReport() TelemetryReport {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)

	bodies := make(chan []byte, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/deployment", func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("/snapshot", func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		select {
		case bodies <- body:
		default:
		}
		rw.WriteHeader(http.StatusAccepted)
	})
	server := httptest.NewServer(mux)
	s.t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	require.NoError(s.t, err)

	reporter, err := telemetry.New(telemetry.Options{
		Database:     s.db,
		Logger:       testutil.Logger(s.t),
		URL:          serverURL,
		DeploymentID: uuid.NewString(),
	})
	require.NoError(s.t, err)
	s.t.Cleanup(reporter.Close)

	report := TelemetryReport{Raw: testutil.RequireReceive(ctx, s.t, bodies)}
	require.NoError(s.t, json.Unmarshal(report.Raw, &report.Snapshot))
	s.Recorder.Record(recordTest, "telemetry report read, %d bytes", len(report.Raw))
	return report
}

// ImportVersion uploads the files and starts a Terraform import job for
// them. It does not wait for the job. A nil templateID makes the first
// version of a template that does not exist yet.
func (s *Scenario) ImportVersion(u *User, templateID uuid.UUID, files map[string]string) codersdk.TemplateVersion {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)

	file, err := u.Client.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(s.t, files)))
	require.NoError(s.t, err)
	version, err := u.Client.CreateTemplateVersion(ctx, s.OrgID, codersdk.CreateTemplateVersionRequest{
		TemplateID:    templateID,
		StorageMethod: codersdk.ProvisionerStorageMethodFile,
		FileID:        file.ID,
		Provisioner:   codersdk.ProvisionerTypeTerraform,
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s started import of version %s", u.Username, version.ID)
	return version
}

// Template creates a template whose first version holds the given files.
func (s *Scenario) Template(u *User, files map[string]string) codersdk.Template {
	s.t.Helper()
	version := s.ImportVersion(u, uuid.Nil, files)
	s.Await(s.VersionJobIs(version.ID, codersdk.ProvisionerJobSucceeded))
	template := coderdtest.CreateTemplate(s.t, u.Client, s.OrgID, version.ID)
	s.Recorder.Record(recordTest, "%s created template %s", u.Username, template.Name)
	return template
}

// StartChat sends the first prompt of a new chat as the user.
func (s *Scenario) StartChat(u *User, prompt string) codersdk.Chat {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	chat, err := u.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		ModelConfigID:  &s.chatModel.ID,
		Content: []codersdk.ChatInputPart{{
			Type: codersdk.ChatInputPartTypeText,
			Text: prompt,
		}},
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s started chat %s: %q", u.Username, chat.ID, shorten(prompt))
	return chat
}

// OpenSession creates a template writing chat for the template, with no
// prompt yet.
func (s *Scenario) OpenSession(u *User, templateID uuid.UUID) codersdk.Chat {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	chat, err := u.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		ModelConfigID:  &s.chatModel.ID,
		TemplateID:     &templateID,
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s opened session %s on template %s", u.Username, chat.ID, templateID)
	return chat
}

// OpenSessionDirectly makes a chat a template writing chat without the
// checks of chat creation. It stands for a session that was opened before
// the deployment turned template writing off.
func (s *Scenario) OpenSessionDirectly(u *User, templateID uuid.UUID) codersdk.Chat {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	chat, err := u.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		ModelConfigID:  &s.chatModel.ID,
	})
	require.NoError(s.t, err)
	userCtx := dbauthz.As(ctx, coderdtest.AuthzUserSubject(u.User))
	template, err := s.API.Database.GetTemplateByID(userCtx, templateID)
	require.NoError(s.t, err)
	drafts := &aitemplate.Drafts{DB: s.API.Database, Pubsub: s.API.Pubsub, Logger: s.API.Logger}
	_, err = drafts.Open(userCtx, s.API.Database, chat.ID, template)
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s got session %s on template %s, written directly", u.Username, chat.ID, templateID)
	return chat
}

// RemoveChatModel deletes the chat model that New created, and leaves its
// provider.
func (s *Scenario) RemoveChatModel() {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	require.NoError(s.t, s.Owner.Client.DeleteChatModel(ctx, s.OrgID, s.chatModel.ID))
	s.Recorder.Record(recordTest, "removed the chat model")
}

// RemoveAIProviders deletes every AI provider, which also leaves no usable
// chat model.
func (s *Scenario) RemoveAIProviders() {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	providers, err := s.Owner.Client.AIProviders(ctx, codersdk.AIProvidersFilter{})
	require.NoError(s.t, err)
	for _, provider := range providers {
		require.NoError(s.t, s.Owner.Client.DeleteAIProvider(ctx, provider.ID.String()))
	}
	s.Recorder.Record(recordTest, "removed %d AI providers", len(providers))
}

// StartSession creates a template writing chat with a first prompt.
func (s *Scenario) StartSession(u *User, templateID uuid.UUID, prompt string) codersdk.Chat {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	chat, err := u.Chats.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: s.OrgID,
		ModelConfigID:  &s.chatModel.ID,
		TemplateID:     &templateID,
		Content: []codersdk.ChatInputPart{{
			Type: codersdk.ChatInputPartTypeText,
			Text: prompt,
		}},
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s started session %s on template %s: %q", u.Username, chat.ID, templateID, shorten(prompt))
	return chat
}

// Prompt sends another prompt to a chat.
func (s *Scenario) Prompt(u *User, chatID uuid.UUID, prompt string) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	_, err := u.Chats.CreateChatMessage(ctx, chatID, codersdk.CreateChatMessageRequest{
		Content: []codersdk.ChatInputPart{{
			Type: codersdk.ChatInputPartTypeText,
			Text: prompt,
		}},
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "%s prompted chat %s: %q", u.Username, chatID, shorten(prompt))
}

// StoreVariableValue stores a value for a template variable on a version,
// as pushing a version with a variable does.
func (s *Scenario) StoreVariableValue(versionID uuid.UUID, name, value string) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	//nolint:gocritic // Only the provisioner daemon writes these rows.
	_, err := s.API.Database.InsertTemplateVersionVariable(dbauthz.AsSystemRestricted(ctx), database.InsertTemplateVersionVariableParams{
		TemplateVersionID: versionID,
		Name:              name,
		Description:       "",
		Type:              "string",
		Value:             value,
		DefaultValue:      "",
		Required:          true,
		Sensitive:         true,
	})
	require.NoError(s.t, err)
	s.Recorder.Record(recordTest, "stored a value for variable %s on version %s", name, versionID)
}

// ChatFailedWith holds when the chat stopped with an error that contains
// the text.
func (*Scenario) ChatFailedWith(u *User, chatID uuid.UUID, text string) Condition {
	return func(ctx context.Context) error {
		chat, err := u.Chats.GetChat(ctx, chatID)
		if err != nil {
			return err
		}
		if chat.Status != codersdk.ChatStatusError {
			return xerrors.Errorf("chat %s is %q, want %q", chatID, chat.Status, codersdk.ChatStatusError)
		}
		if chat.LastError == nil || !strings.Contains(chat.LastError.Message+" "+chat.LastError.Detail, text) {
			return xerrors.Errorf("chat %s failed with %+v, want %q", chatID, chat.LastError, text)
		}
		return nil
	}
}

// ToolResults returns the results of every call to the named tool in the
// chat, oldest first.
func (s *Scenario) ToolResults(u *User, chatID uuid.UUID, tool string) []codersdk.ChatMessagePart {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	messages, err := u.Chats.GetChatMessages(ctx, chatID, nil)
	require.NoError(s.t, err)
	sorted := append([]codersdk.ChatMessage(nil), messages.Messages...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	var results []codersdk.ChatMessagePart
	for _, message := range sorted {
		for _, part := range message.Content {
			if part.Type == codersdk.ChatMessagePartTypeToolResult && part.ToolName == tool {
				results = append(results, part)
			}
		}
	}
	return results
}

// AwaitTurnEnded waits until the chat has answered the newest prompt and
// stopped working.
func (s *Scenario) AwaitTurnEnded(chatID uuid.UUID) {
	s.t.Helper()
	ctx := testutil.Context(s.t, turnTimeout)
	var status codersdk.ChatStatus
	ok := testutil.Eventually(ctx, s.t, func(ctx context.Context) bool {
		chat, err := s.Owner.Chats.GetChat(ctx, chatID)
		if err != nil {
			return false
		}
		status = chat.Status
		if status == codersdk.ChatStatusRunning || status == codersdk.ChatStatusInterrupting {
			return false
		}
		// A chat that has not started its turn is not running either, so
		// the status alone cannot tell the two apart. A turn that ran left
		// a message after the user's prompt.
		messages, err := s.Owner.Chats.GetChatMessages(ctx, chatID, nil)
		if err != nil || len(messages.Messages) == 0 {
			return false
		}
		newest := messages.Messages[0]
		for _, message := range messages.Messages {
			if message.ID > newest.ID {
				newest = message
			}
		}
		return newest.Role != codersdk.ChatMessageRoleUser
	}, testutil.IntervalFast)
	require.True(s.t, ok, "chat %s did not end its turn, status %q", chatID, status)
	require.NoError(s.t, chatd.WaitUntilIdleForTest(ctx, s.API.ChatDaemon()))
	s.Recorder.Record(recordTest, "chat %s turn ended with status %s", chatID, status)
}

// Condition is one check on the state of the scenario. It returns nil when
// the state is as expected and an error that says what differs otherwise.
type Condition func(ctx context.Context) error

// Assert checks each condition once.
func (s *Scenario) Assert(conditions ...Condition) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	for _, condition := range conditions {
		require.NoError(s.t, condition(ctx))
	}
}

// Await checks each condition again and again until it holds.
func (s *Scenario) Await(conditions ...Condition) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	for _, condition := range conditions {
		var last error
		ok := testutil.Eventually(ctx, s.t, func(ctx context.Context) bool {
			last = condition(ctx)
			return last == nil
		}, testutil.IntervalFast)
		if !ok {
			require.NoError(s.t, last, "condition did not hold in time")
		}
	}
}

// VersionJobIs holds when the version's import job has the given status.
func (s *Scenario) VersionJobIs(versionID uuid.UUID, status codersdk.ProvisionerJobStatus) Condition {
	return func(ctx context.Context) error {
		version, err := s.Owner.Client.TemplateVersion(ctx, versionID)
		if err != nil {
			return err
		}
		if version.Job.Status != status {
			return xerrors.Errorf("version %s job is %q (error %q), want %q",
				versionID, version.Job.Status, version.Job.Error, status)
		}
		return nil
	}
}

// VersionJobFailedWith holds when the version's import job failed and its
// error contains the text.
func (s *Scenario) VersionJobFailedWith(versionID uuid.UUID, text string) Condition {
	return func(ctx context.Context) error {
		if err := s.VersionJobIs(versionID, codersdk.ProvisionerJobFailed)(ctx); err != nil {
			return err
		}
		version, err := s.Owner.Client.TemplateVersion(ctx, versionID)
		if err != nil {
			return err
		}
		if !strings.Contains(version.Job.Error, text) {
			return xerrors.Errorf("version %s job error is %q, want it to contain %q",
				versionID, version.Job.Error, text)
		}
		return nil
	}
}

// CheckIs holds when the draft check has the given status.
func (*Scenario) CheckIs(u *User, chatID, checkID uuid.UUID, status codersdk.TemplateDraftCheckStatus) Condition {
	return func(ctx context.Context) error {
		check, err := u.Client.TemplateDraftCheck(ctx, chatID, checkID)
		if err != nil {
			return err
		}
		if check.Status != status {
			return xerrors.Errorf("check %s is %q (error %q), want %q", checkID, check.Status, check.Error, status)
		}
		return nil
	}
}

// ChatRanTool holds when the chat has a result for a call to the named tool
// and the result is not an error.
func (*Scenario) ChatRanTool(u *User, chatID uuid.UUID, tool string) Condition {
	return func(ctx context.Context) error {
		messages, err := u.Chats.GetChatMessages(ctx, chatID, nil)
		if err != nil {
			return err
		}
		for _, message := range messages.Messages {
			for _, part := range message.Content {
				if part.Type != codersdk.ChatMessagePartTypeToolResult || part.ToolName != tool {
					continue
				}
				if part.IsError {
					return xerrors.Errorf("chat %s: tool %q returned an error: %s", chatID, tool, part.Result)
				}
				return nil
			}
		}
		return xerrors.Errorf("chat %s has no result for tool %q", chatID, tool)
	}
}

// ChatLastReplyIs holds when the newest assistant text in the chat is the
// given text.
func (*Scenario) ChatLastReplyIs(u *User, chatID uuid.UUID, text string) Condition {
	return func(ctx context.Context) error {
		messages, err := u.Chats.GetChatMessages(ctx, chatID, nil)
		if err != nil {
			return err
		}
		last := ""
		for _, message := range messages.Messages {
			if message.Role != codersdk.ChatMessageRoleAssistant {
				continue
			}
			for _, part := range message.Content {
				if part.Type == codersdk.ChatMessagePartTypeText {
					last = part.Text
				}
			}
		}
		if last != text {
			return xerrors.Errorf("chat %s: last reply is %q, want %q", chatID, last, text)
		}
		return nil
	}
}
