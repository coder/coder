// Package aitemplate holds the server side of template writing chats: the
// draft a chat edits, the proposal that waits for the user, and the check of
// draft files through a hidden template version.
package aitemplate

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/provisionerjobs"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
)

// CheckVersionNamePrefix starts the name of every hidden version made for a
// check. Version names are unique in a template, so the prefix keeps a check
// from taking a name a user would choose.
const CheckVersionNamePrefix = "ai-check-"

const tarMimeType = "application/x-tar"

var (
	// ErrProposalWaiting means the draft already holds a proposal the user
	// has not accepted or rejected.
	ErrProposalWaiting = xerrors.New("a proposal is already waiting on this draft")
	// ErrNoProposal means there is nothing to accept, reject or compare.
	ErrNoProposal = xerrors.New("no proposal is waiting on this draft")
	// ErrNoChanges means a proposal would leave every file as it is.
	ErrNoChanges = xerrors.New("the proposal changes no file")
	// ErrInvalidPath means a proposed file path is empty or leaves the
	// template directory.
	ErrInvalidPath = xerrors.New("invalid file path")
	// ErrCheckNotFound means the ID is not a check of this draft's template.
	ErrCheckNotFound = xerrors.New("check not found")
	// ErrDraftClosed means the draft was published and cannot change.
	ErrDraftClosed = xerrors.New("the draft was published and is closed")
	// ErrFilesNotChecked means the accepted files are not the files of a
	// check that passed.
	ErrFilesNotChecked = xerrors.New("the files have not passed a check")
	// ErrVersionNameTaken means the template already has a version with
	// the name chosen for the published version.
	ErrVersionNameTaken = xerrors.New("a version with this name already exists")
	// ErrActivateNeedsCheckedVersion means a publish asked for a new import
	// and for the version to become active. A version cannot be active
	// before its import has finished.
	ErrActivateNeedsCheckedVersion = xerrors.New("a newly imported version cannot be made active in the same call")
	// ErrProposalCheckFailed means the newest check of the waiting proposal
	// failed, so the proposal cannot be accepted.
	ErrProposalCheckFailed = xerrors.New("the last check of the waiting proposal failed")
	// ErrTemplateChanged means the template's active version is no longer
	// the one the draft was opened from, and the publish did not say to go
	// ahead anyway.
	ErrTemplateChanged = xerrors.New("the template changed since this draft was opened")
)

// FileChange sets the content of one file, or deletes the file when Content
// is nil.
type FileChange struct {
	Path    string
	Content *string
}

// FileState selects which files of a draft to read.
type FileState string

const (
	// FileStateAccepted is the files the user has accepted so far.
	FileStateAccepted FileState = "accepted"
	// FileStateCurrent is the waiting proposal when there is one, and the
	// accepted files otherwise. It is what the agent works on and what a
	// check runs against.
	FileStateCurrent FileState = "current"
)

// Drafts reads and changes template drafts. Every method runs with the
// permissions of the actor in ctx.
type Drafts struct {
	DB     database.Store
	Pubsub pubsub.Pubsub
	Logger slog.Logger
	// Metrics may be nil.
	Metrics *Metrics
}

// Open creates the draft of a chat from the template's active version. It
// takes the store so it can run inside the transaction that creates the
// chat.
func (*Drafts) Open(ctx context.Context, store database.Store, chatID uuid.UUID, template database.Template) (database.TemplateDraft, error) {
	version, err := store.GetTemplateVersionByID(ctx, template.ActiveVersionID)
	if err != nil {
		return database.TemplateDraft{}, xerrors.Errorf("get active version: %w", err)
	}
	job, err := store.GetProvisionerJobByID(ctx, version.JobID)
	if err != nil {
		return database.TemplateDraft{}, xerrors.Errorf("get active version job: %w", err)
	}
	draft, err := store.InsertTemplateDraft(ctx, database.InsertTemplateDraftParams{
		ChatID:         chatID,
		TemplateID:     template.ID,
		BaseVersionID:  version.ID,
		AcceptedFileID: job.FileID,
		CreatedAt:      dbtime.Now(),
	})
	if err != nil {
		return database.TemplateDraft{}, xerrors.Errorf("insert draft: %w", err)
	}
	return draft, nil
}

// Get returns the draft of a chat. It returns sql.ErrNoRows when the chat is
// not a template writing chat.
func (d *Drafts) Get(ctx context.Context, chatID uuid.UUID) (database.TemplateDraft, error) {
	return d.DB.GetTemplateDraftByChatID(ctx, chatID)
}

// Files returns the text files of a draft, by path.
func (d *Drafts) Files(ctx context.Context, chatID uuid.UUID, state FileState) (map[string]string, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return nil, err
	}
	return d.readFiles(ctx, fileID(draft, state))
}

// Propose applies the changes to the accepted files and stores the result as
// the draft's proposal. The summary is one sentence that says what the
// proposal does. It is kept for the version message when the user accepts. It fails with ErrProposalWaiting when a proposal
// already waits.
func (d *Drafts) Propose(ctx context.Context, chatID, actorID uuid.UUID, changes []FileChange, summary string) (database.TemplateDraft, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	if draft.ProposalFileID.Valid {
		return database.TemplateDraft{}, ErrProposalWaiting
	}
	return d.writeProposal(ctx, draft, actorID, changes, summary)
}

// Edit applies the changes to the draft's current files and stores the
// result as the proposal. Unlike Propose it changes a proposal that already
// waits, so an agent can edit, check and edit again before the user decides.
func (d *Drafts) Edit(ctx context.Context, chatID, actorID uuid.UUID, changes []FileChange, summary string) (database.TemplateDraft, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	return d.writeProposal(ctx, draft, actorID, changes, summary)
}

func (d *Drafts) writeProposal(ctx context.Context, draft database.TemplateDraft, actorID uuid.UUID, changes []FileChange, summary string) (database.TemplateDraft, error) {
	if draft.ClosedAt.Valid {
		return database.TemplateDraft{}, ErrDraftClosed
	}
	files, err := d.readFiles(ctx, fileID(draft, FileStateCurrent))
	if err != nil {
		return database.TemplateDraft{}, err
	}
	if err := applyChanges(files, changes); err != nil {
		return database.TemplateDraft{}, err
	}

	archive, err := writeTar(files)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	proposalFileID, err := d.storeArchive(ctx, actorID, archive)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	updated, err := d.DB.SetTemplateDraftProposal(ctx, database.SetTemplateDraftProposalParams{
		ChatID:                 draft.ChatID,
		ProposalFileID:         proposalFileID,
		ProposalSummary:        addSummary(draft, summary),
		ExpectedProposalFileID: draft.ProposalFileID,
		UpdatedAt:              dbtime.Now(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		// Another writer changed the proposal after the read above.
		return database.TemplateDraft{}, ErrProposalWaiting
	}
	if err != nil {
		return database.TemplateDraft{}, xerrors.Errorf("store proposal: %w", err)
	}
	return updated, nil
}

// applyChanges changes files in place. It fails with ErrNoChanges when every
// file stays as it is.
func applyChanges(files map[string]string, changes []FileChange) error {
	changed := false
	for _, change := range changes {
		name, err := cleanPath(change.Path)
		if err != nil {
			return err
		}
		before, existed := files[name]
		if change.Content == nil {
			delete(files, name)
			changed = changed || existed
			continue
		}
		files[name] = *change.Content
		changed = changed || !existed || before != *change.Content
	}
	if !changed {
		return ErrNoChanges
	}
	return nil
}

// FileDiff is one file that the proposal adds, changes or deletes.
type FileDiff struct {
	Path   string
	Status codersdk.TemplateDraftFileStatus
	Before string
	After  string
}

// Diff compares the waiting proposal with the accepted files.
func (d *Drafts) Diff(ctx context.Context, chatID uuid.UUID) ([]FileDiff, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return nil, err
	}
	if !draft.ProposalFileID.Valid {
		return nil, ErrNoProposal
	}
	accepted, err := d.readFiles(ctx, draft.AcceptedFileID)
	if err != nil {
		return nil, err
	}
	proposed, err := d.readFiles(ctx, draft.ProposalFileID.UUID)
	if err != nil {
		return nil, err
	}

	var diffs []FileDiff
	for name, after := range proposed {
		before, existed := accepted[name]
		switch {
		case !existed:
			diffs = append(diffs, FileDiff{Path: name, Status: codersdk.TemplateDraftFileAdded, After: after})
		case before != after:
			diffs = append(diffs, FileDiff{Path: name, Status: codersdk.TemplateDraftFileModified, Before: before, After: after})
		}
	}
	for name, before := range accepted {
		if _, kept := proposed[name]; !kept {
			diffs = append(diffs, FileDiff{Path: name, Status: codersdk.TemplateDraftFileDeleted, Before: before})
		}
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].Path < diffs[j].Path })
	return diffs, nil
}

// addSummary returns the summaries of the proposal after one more edit, one
// on each line. An edit on a proposal that already waits adds to it, so its
// summary is kept beside the earlier ones. Replacing them would leave
// changes out of the version message.
func addSummary(draft database.TemplateDraft, summary string) string {
	summary = strings.Join(strings.Fields(summary), " ")
	if !draft.ProposalFileID.Valid || draft.ProposalSummary == "" {
		return summary
	}
	earlier := strings.Split(draft.ProposalSummary, "\n")
	if summary == "" || slices.Contains(earlier, summary) {
		return draft.ProposalSummary
	}
	return draft.ProposalSummary + "\n" + summary
}

// Accept makes the waiting proposal the accepted files. It fails with
// ErrProposalCheckFailed when the newest check of the proposal failed, so
// files that are known to be broken do not become the accepted files.
func (d *Drafts) Accept(ctx context.Context, chatID uuid.UUID) (database.TemplateDraft, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	check, err := d.ProposalCheck(ctx, draft)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	if check != nil && check.Status == codersdk.TemplateDraftCheckFailed {
		return database.TemplateDraft{}, ErrProposalCheckFailed
	}
	return d.resolve(ctx, chatID, true)
}

// Reject drops the waiting proposal, which puts the draft back at the last
// accepted files.
func (d *Drafts) Reject(ctx context.Context, chatID uuid.UUID) (database.TemplateDraft, error) {
	return d.resolve(ctx, chatID, false)
}

func (d *Drafts) resolve(ctx context.Context, chatID uuid.UUID, accept bool) (database.TemplateDraft, error) {
	draft, err := d.DB.ResolveTemplateDraftProposal(ctx, database.ResolveTemplateDraftProposalParams{
		ChatID:    chatID,
		Accept:    accept,
		UpdatedAt: dbtime.Now(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		// The update matches no row both when the chat has no draft and
		// when the draft has no proposal. Get tells the two apart.
		existing, getErr := d.Get(ctx, chatID)
		if getErr != nil {
			return database.TemplateDraft{}, getErr
		}
		if existing.ClosedAt.Valid {
			return database.TemplateDraft{}, ErrDraftClosed
		}
		return database.TemplateDraft{}, ErrNoProposal
	}
	return draft, err
}

// Check is the result of running a template import on draft files.
type Check struct {
	ID     uuid.UUID
	Status codersdk.TemplateDraftCheckStatus
	// Error is the provisioner's error text when the check failed.
	Error string
	// ErrorLogs holds the error lines of the import log when the check
	// failed. Terraform writes what is wrong with the files there, and the
	// job's error often says only that Terraform failed.
	ErrorLogs []string
}

const (
	maxCheckErrorLogLines = 40
	maxCheckErrorLogBytes = 4096
)

// StartCheck runs a template import on the draft's current files. The import
// needs a template version to belong to, so it creates one that is hidden
// from the version list. The check's ID is the ID of the import job.
func (d *Drafts) StartCheck(ctx context.Context, chatID, actorID uuid.UUID) (Check, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return Check{}, err
	}
	if draft.ClosedAt.Valid {
		return Check{}, ErrDraftClosed
	}
	template, err := d.DB.GetTemplateByID(ctx, draft.TemplateID)
	if err != nil {
		return Check{}, xerrors.Errorf("get template: %w", err)
	}
	checkedFileID := fileID(draft, FileStateCurrent)
	files, err := d.readFiles(ctx, checkedFileID)
	if err != nil {
		return Check{}, err
	}

	versionID := uuid.New()
	var job database.ProvisionerJob
	err = d.DB.InTx(func(tx database.Store) error {
		job, err = d.insertImport(ctx, tx, importParams{
			template:  template,
			actorID:   actorID,
			fileID:    checkedFileID,
			versionID: versionID,
			name:      CheckVersionNamePrefix + versionID.String(),
			hidden:    true,
		})
		if err != nil {
			return err
		}
		now := dbtime.Now()
		if err := tx.InsertTemplateDraftCheck(ctx, database.InsertTemplateDraftCheckParams{
			JobID:     job.ID,
			ChatID:    chatID,
			CreatedAt: now,
		}); err != nil {
			return xerrors.Errorf("record check: %w", err)
		}
		return tx.SetTemplateDraftCheck(ctx, database.SetTemplateDraftCheckParams{
			ChatID:           chatID,
			CheckJobID:       job.ID,
			CheckFingerprint: Fingerprint(files),
			UpdatedAt:        now,
		})
	}, nil)
	if err != nil {
		return Check{}, err
	}

	d.postJob(ctx, job)
	return Check{ID: job.ID, Status: codersdk.TemplateDraftCheckRunning}, nil
}

type importParams struct {
	template  database.Template
	actorID   uuid.UUID
	fileID    uuid.UUID
	versionID uuid.UUID
	name      string
	message   string
	hidden    bool
}

// insertImport queues a template import of an archive and creates the
// version the import belongs to. It inserts the rows directly, so no audit
// entry is written here.
func (*Drafts) insertImport(ctx context.Context, tx database.Store, p importParams) (database.ProvisionerJob, error) {
	activeVersion, err := tx.GetTemplateVersionByID(ctx, p.template.ActiveVersionID)
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("get active version: %w", err)
	}
	activeJob, err := tx.GetProvisionerJobByID(ctx, activeVersion.JobID)
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("get active version job: %w", err)
	}
	jobInput, err := json.Marshal(provisionerdserver.TemplateVersionImportJob{
		TemplateID:        uuid.NullUUID{UUID: p.template.ID, Valid: true},
		TemplateVersionID: p.versionID,
	})
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("marshal job input: %w", err)
	}
	traceMetadata, err := json.Marshal(tracing.MetadataFromContext(ctx))
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("marshal job metadata: %w", err)
	}

	now := dbtime.Now()
	job, err := tx.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      now,
		UpdatedAt:      now,
		OrganizationID: p.template.OrganizationID,
		InitiatorID:    p.actorID,
		Provisioner:    p.template.Provisioner,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         p.fileID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		Input:          jobInput,
		Tags:           checkJobTags(p.actorID, activeJob.Tags),
		TraceMetadata:  pqtype.NullRawMessage{Valid: true, RawMessage: traceMetadata},
		LogsOverflowed: false,
	})
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("insert provisioner job: %w", err)
	}
	err = tx.InsertTemplateVersion(ctx, database.InsertTemplateVersionParams{
		ID:              p.versionID,
		TemplateID:      uuid.NullUUID{UUID: p.template.ID, Valid: true},
		OrganizationID:  p.template.OrganizationID,
		CreatedAt:       now,
		UpdatedAt:       now,
		Name:            p.name,
		Message:         p.message,
		Readme:          "",
		JobID:           job.ID,
		CreatedBy:       p.actorID,
		SourceExampleID: sql.NullString{},
	})
	if database.IsUniqueViolation(err, database.UniqueTemplateVersionsTemplateIDNameKey) {
		return database.ProvisionerJob{}, ErrVersionNameTaken
	}
	if err != nil {
		return database.ProvisionerJob{}, xerrors.Errorf("insert version: %w", err)
	}
	if p.hidden {
		if err := tx.HideTemplateVersion(ctx, p.versionID); err != nil {
			return database.ProvisionerJob{}, xerrors.Errorf("hide check version: %w", err)
		}
	}
	return job, nil
}

func (d *Drafts) postJob(ctx context.Context, job database.ProvisionerJob) {
	if err := provisionerjobs.PostJob(d.Pubsub, job); err != nil {
		// Provisioner daemons also poll for jobs, so the import still runs.
		d.Logger.Warn(ctx, "failed to post import job to pubsub", slog.F("job_id", job.ID), slog.Error(err))
	}
}

// Check returns the state of a check that StartCheck created.
func (d *Drafts) Check(ctx context.Context, chatID, checkID uuid.UUID) (Check, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return Check{}, err
	}
	version, err := d.DB.GetTemplateVersionByJobID(ctx, checkID)
	if errors.Is(err, sql.ErrNoRows) {
		return Check{}, ErrCheckNotFound
	}
	if err != nil {
		return Check{}, xerrors.Errorf("get check version: %w", err)
	}
	if !version.Hidden || version.TemplateID.UUID != draft.TemplateID {
		return Check{}, ErrCheckNotFound
	}
	return d.checkOfJob(ctx, checkID)
}

// ProposalCheck returns the newest check that ran on the files of the
// waiting proposal. It returns nil when no proposal waits or when its files
// have not been checked.
func (d *Drafts) ProposalCheck(ctx context.Context, draft database.TemplateDraft) (*Check, error) {
	if !draft.ProposalFileID.Valid {
		return nil, nil //nolint:nilnil // No proposal waits, so no check exists.
	}
	return d.newestCheckOfFiles(ctx, draft, draft.ProposalFileID.UUID)
}

// newestCheckOfFiles returns the newest check the draft ran on one stored
// archive. It returns nil when the draft has not checked the archive.
func (d *Drafts) newestCheckOfFiles(ctx context.Context, draft database.TemplateDraft, archiveID uuid.UUID) (*Check, error) {
	jobID, err := d.DB.GetNewestTemplateDraftCheckJobID(ctx, database.GetNewestTemplateDraftCheckJobIDParams{
		ChatID:     draft.ChatID,
		TemplateID: draft.TemplateID,
		FileID:     archiveID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // The files have not been checked.
	}
	if err != nil {
		return nil, xerrors.Errorf("get newest check of the files: %w", err)
	}
	check, err := d.checkOfJob(ctx, jobID)
	if err != nil {
		return nil, err
	}
	return &check, nil
}

func (d *Drafts) checkOfJob(ctx context.Context, jobID uuid.UUID) (Check, error) {
	job, err := d.DB.GetProvisionerJobByID(ctx, jobID)
	if err != nil {
		return Check{}, xerrors.Errorf("get check job: %w", err)
	}

	check := Check{ID: jobID}
	switch job.JobStatus {
	case database.ProvisionerJobStatusSucceeded:
		check.Status = codersdk.TemplateDraftCheckPassed
	case database.ProvisionerJobStatusFailed, database.ProvisionerJobStatusCanceled:
		check.Status = codersdk.TemplateDraftCheckFailed
		check.Error = job.Error.String
		check.ErrorLogs = d.checkErrorLogs(ctx, jobID)
	default:
		check.Status = codersdk.TemplateDraftCheckRunning
	}
	return check, nil
}

// checkErrorLogs returns the newest error lines of a failed import, within
// a size limit so that a long log cannot fill the model's context. A check
// still reports its failure when the log cannot be read.
func (d *Drafts) checkErrorLogs(ctx context.Context, jobID uuid.UUID) []string {
	logs, err := d.DB.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID})
	if err != nil {
		d.Logger.Warn(ctx, "failed to read the log of a failed check", slog.F("job_id", jobID), slog.Error(err))
		return nil
	}
	var lines []string
	for _, log := range logs {
		if log.Level != database.LogLevelError || strings.TrimSpace(log.Output) == "" {
			continue
		}
		lines = append(lines, log.Output)
	}
	return newestLines(lines, maxCheckErrorLogLines, maxCheckErrorLogBytes)
}

// newestLines keeps the lines at the end that fit in both limits. A single
// line that is longer than the byte limit is cut, so a failed check always
// reports something when the log has an error line.
func newestLines(lines []string, maxLines, maxBytes int) []string {
	start := len(lines)
	size := 0
	for start > 0 && len(lines)-start < maxLines {
		size += len(lines[start-1])
		if size > maxBytes {
			break
		}
		start--
	}
	if start == len(lines) && len(lines) > 0 {
		last := lines[len(lines)-1]
		return []string{last[:maxBytes]}
	}
	return lines[start:]
}

// checkJobTags routes a check to the provisioners that imported the active
// version. The owner tag is set again for the actor, as it is when a user
// creates a version. Otherwise a check on a version that another user
// imported with user-scoped tags would carry that user's owner tag.
func checkJobTags(actorID uuid.UUID, activeVersionTags map[string]string) map[string]string {
	return provisionersdk.MutateTags(actorID, activeVersionTags)
}

func fileID(draft database.TemplateDraft, state FileState) uuid.UUID {
	if state == FileStateCurrent && draft.ProposalFileID.Valid {
		return draft.ProposalFileID.UUID
	}
	return draft.AcceptedFileID
}

func (d *Drafts) readFiles(ctx context.Context, id uuid.UUID) (map[string]string, error) {
	file, err := d.DB.GetFileByID(ctx, id)
	if err != nil {
		return nil, xerrors.Errorf("get archive: %w", err)
	}
	if file.Mimetype != tarMimeType {
		return nil, xerrors.Errorf("unsupported archive type %q", file.Mimetype)
	}
	return readTar(file.Data)
}

func (d *Drafts) storeArchive(ctx context.Context, actorID uuid.UUID, archive []byte) (uuid.UUID, error) {
	sum := sha256.Sum256(archive)
	hash := hex.EncodeToString(sum[:])
	// Files are unique for each hash and creator, so the same content
	// proposed twice reuses the stored row.
	existing, err := d.DB.GetFileByHashAndCreator(ctx, database.GetFileByHashAndCreatorParams{
		Hash:      hash,
		CreatedBy: actorID,
	})
	if err == nil {
		return existing.ID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, xerrors.Errorf("look up archive: %w", err)
	}
	file, err := d.DB.InsertFile(ctx, database.InsertFileParams{
		ID:        uuid.New(),
		Hash:      hash,
		CreatedBy: actorID,
		CreatedAt: dbtime.Now(),
		Mimetype:  tarMimeType,
		Data:      archive,
	})
	if database.IsUniqueViolation(err, database.UniqueFilesHashCreatedByKey) {
		// Another request of the same user stored the same content between
		// the lookup and the insert.
		existing, err := d.DB.GetFileByHashAndCreator(ctx, database.GetFileByHashAndCreatorParams{
			Hash:      hash,
			CreatedBy: actorID,
		})
		if err != nil {
			return uuid.Nil, xerrors.Errorf("look up archive: %w", err)
		}
		return existing.ID, nil
	}
	if err != nil {
		return uuid.Nil, xerrors.Errorf("store archive: %w", err)
	}
	return file.ID, nil
}

func cleanPath(name string) (string, error) {
	cleaned := path.Clean(strings.TrimPrefix(name, "./"))
	if name == "" || cleaned == "." || path.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", xerrors.Errorf("%w: %q", ErrInvalidPath, name)
	}
	return cleaned, nil
}

func readTar(archive []byte) (map[string]string, error) {
	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, xerrors.Errorf("read archive: %w", err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			return nil, xerrors.Errorf("read %q from archive: %w", header.Name, err)
		}
		files[path.Clean(header.Name)] = string(content)
	}
}

// writeTar writes the files in path order, so the same files always give
// the same archive and the same hash.
func writeTar(files map[string]string) ([]byte, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, name := range names {
		content := files[name]
		err := writer.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		})
		if err != nil {
			return nil, xerrors.Errorf("write %q to archive: %w", name, err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			return nil, xerrors.Errorf("write %q to archive: %w", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, xerrors.Errorf("close archive: %w", err)
	}
	return buffer.Bytes(), nil
}
