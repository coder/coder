package aitemplate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/util/namesgenerator"
	"github.com/coder/coder/v2/codersdk"
)

// Fingerprint identifies a set of files by their paths and contents. Two
// drafts with the same files have the same fingerprint, whatever archive
// they are stored in.
func Fingerprint(files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	hash := sha256.New()
	// Each part is written with its length first, so a path and a content
	// cannot be read as one another.
	write := func(part string) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(part))
	}
	for _, name := range names {
		write(name)
		write(files[name])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// State says what can be done with a draft now.
type State struct {
	// FilesChecked is true when the accepted files are the files of the
	// newest check and that check passed.
	FilesChecked bool
	// LastCheck is the newest check on the draft, if there was one.
	LastCheck *Check
}

// State reads whether the draft's accepted files have passed a check.
func (d *Drafts) State(ctx context.Context, draft database.TemplateDraft) (State, error) {
	if !draft.CheckJobID.Valid {
		return State{}, nil
	}
	check, err := d.checkOfJob(ctx, draft.CheckJobID.UUID)
	if err != nil {
		return State{}, err
	}
	state := State{LastCheck: &check}
	if check.Status != codersdk.TemplateDraftCheckPassed || draft.ProposalFileID.Valid {
		return state, nil
	}
	files, err := d.readFiles(ctx, draft.AcceptedFileID)
	if err != nil {
		return State{}, err
	}
	state.FilesChecked = Fingerprint(files) == draft.CheckFingerprint
	return state, nil
}

// HandEdit applies changes the user made directly to the accepted files. It
// fails with ErrProposalWaiting while a proposal waits, because the proposal
// was written against the files as they were.
func (d *Drafts) HandEdit(ctx context.Context, chatID, actorID uuid.UUID, changes []FileChange) (database.TemplateDraft, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	if draft.ClosedAt.Valid {
		return database.TemplateDraft{}, ErrDraftClosed
	}
	if draft.ProposalFileID.Valid {
		return database.TemplateDraft{}, ErrProposalWaiting
	}
	files, err := d.readFiles(ctx, draft.AcceptedFileID)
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
	acceptedFileID, err := d.storeArchive(ctx, actorID, archive)
	if err != nil {
		return database.TemplateDraft{}, err
	}
	updated, err := d.DB.SetTemplateDraftAcceptedFiles(ctx, database.SetTemplateDraftAcceptedFilesParams{
		ChatID:                 chatID,
		AcceptedFileID:         acceptedFileID,
		ExpectedAcceptedFileID: draft.AcceptedFileID,
		UpdatedAt:              dbtime.Now(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		// The draft changed after the read above, for example the agent
		// wrote a proposal.
		return database.TemplateDraft{}, ErrProposalWaiting
	}
	if err != nil {
		return database.TemplateDraft{}, xerrors.Errorf("store hand edit: %w", err)
	}
	return updated, nil
}

// WrittenWithCoderAgents marks a version published from a draft in which the
// user accepted at least one proposal. A draft the user changed only by
// hand publishes an unmarked version.
const WrittenWithCoderAgents = "coder_agents"

// PublishMode selects how a publish makes its template version.
type PublishMode string

const (
	// PublishCheckedVersion makes the hidden version of the passed check
	// visible. No second import runs.
	PublishCheckedVersion PublishMode = "checked_version"
	// PublishNewVersion creates a new version from the draft's files and
	// starts an import for it.
	PublishNewVersion PublishMode = "new_version"
)

// PublishOptions are the choices the user makes when publishing.
type PublishOptions struct {
	// Name of the new version. A name is generated when it is empty.
	Name       string
	Message    string
	MakeActive bool
	Mode       PublishMode
}

// Publish turns the draft's accepted files into a template version and
// closes the draft. It fails with ErrFilesNotChecked unless the accepted
// files are exactly the files of the newest check and that check passed.
func (d *Drafts) Publish(ctx context.Context, chatID, actorID uuid.UUID, opts PublishOptions) (database.TemplateVersion, error) {
	version, err := d.publishDraft(ctx, chatID, actorID, opts)
	if err != nil {
		d.Metrics.publishRefused(err)
		return database.TemplateVersion{}, err
	}
	d.Metrics.published(opts, version.WrittenWith == WrittenWithCoderAgents)
	return version, nil
}

func (d *Drafts) publishDraft(ctx context.Context, chatID, actorID uuid.UUID, opts PublishOptions) (database.TemplateVersion, error) {
	draft, err := d.Get(ctx, chatID)
	if err != nil {
		return database.TemplateVersion{}, err
	}
	if draft.ClosedAt.Valid {
		return database.TemplateVersion{}, ErrDraftClosed
	}
	if draft.ProposalFileID.Valid {
		return database.TemplateVersion{}, ErrProposalWaiting
	}
	if opts.Mode == PublishNewVersion && opts.MakeActive {
		return database.TemplateVersion{}, ErrActivateNeedsCheckedVersion
	}
	state, err := d.State(ctx, draft)
	if err != nil {
		return database.TemplateVersion{}, err
	}
	if !state.FilesChecked {
		return database.TemplateVersion{}, ErrFilesNotChecked
	}
	template, err := d.DB.GetTemplateByID(ctx, draft.TemplateID)
	if err != nil {
		return database.TemplateVersion{}, xerrors.Errorf("get template: %w", err)
	}
	name := opts.Name
	if name == "" {
		name = namesgenerator.NameDigitWith("_")
	}

	var (
		versionID uuid.UUID
		newJob    *database.ProvisionerJob
	)
	err = d.DB.InTx(func(tx database.Store) error {
		now := dbtime.Now()
		switch opts.Mode {
		case PublishNewVersion:
			versionID = uuid.New()
			job, err := d.insertImport(ctx, tx, importParams{
				template:  template,
				actorID:   actorID,
				fileID:    draft.AcceptedFileID,
				versionID: versionID,
				name:      name,
				message:   opts.Message,
			})
			if err != nil {
				return err
			}
			newJob = &job
		default:
			checked, err := tx.GetTemplateVersionByJobID(ctx, draft.CheckJobID.UUID)
			if err != nil {
				return xerrors.Errorf("get checked version: %w", err)
			}
			versionID, err = tx.PublishHiddenTemplateVersion(ctx, database.PublishHiddenTemplateVersionParams{
				ID:        checked.ID,
				Name:      name,
				Message:   opts.Message,
				UpdatedAt: now,
			})
			if database.IsUniqueViolation(err, database.UniqueTemplateVersionsTemplateIDNameKey) {
				return ErrVersionNameTaken
			}
			if errors.Is(err, sql.ErrNoRows) {
				// Another draft of this template was checked on the same
				// job and published it first. That cannot happen today,
				// because each check has its own job.
				return ErrFilesNotChecked
			}
			if err != nil {
				return xerrors.Errorf("publish checked version: %w", err)
			}
			if opts.MakeActive {
				err = tx.UpdateTemplateActiveVersionByID(ctx, database.UpdateTemplateActiveVersionByIDParams{
					ID:              template.ID,
					ActiveVersionID: versionID,
					UpdatedAt:       now,
				})
				if err != nil {
					return xerrors.Errorf("make version active: %w", err)
				}
			}
		}
		if draft.AcceptedProposals > 0 {
			err := tx.SetTemplateVersionWrittenWith(ctx, database.SetTemplateVersionWrittenWithParams{
				ID:          versionID,
				WrittenWith: WrittenWithCoderAgents,
			})
			if err != nil {
				return xerrors.Errorf("mark version: %w", err)
			}
		}
		_, err := tx.CloseTemplateDraft(ctx, database.CloseTemplateDraftParams{
			ChatID:             chatID,
			PublishedVersionID: versionID,
			ClosedAt:           now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDraftClosed
		}
		if err != nil {
			return xerrors.Errorf("close draft: %w", err)
		}
		return nil
	}, nil)
	if err != nil {
		return database.TemplateVersion{}, err
	}
	if newJob != nil {
		d.postJob(ctx, *newJob)
	}
	return d.DB.GetTemplateVersionByID(ctx, versionID)
}

// VersionMessage builds the suggested message of the published version
// from the summaries of the accepted proposals. It uses no model, so
// publishing does not depend on the provider.
func VersionMessage(summaries []string) string {
	switch len(summaries) {
	case 0:
		return ""
	case 1:
		return summaries[0]
	}
	var message strings.Builder
	for _, summary := range summaries {
		_, _ = message.WriteString("- " + summary + "\n")
	}
	return strings.TrimSuffix(message.String(), "\n")
}

// MarkFilesRead records that the agent has read the files after a hand
// edit, so it is not told about the same hand edit again.
func (d *Drafts) MarkFilesRead(ctx context.Context, chatID uuid.UUID) error {
	return d.DB.ClearTemplateDraftHandEdited(ctx, chatID)
}
