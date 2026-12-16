package provisionerdserver

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// The errors that the job of a template version import or dry-run ends with
// at pick-up: a read of its foundation that fails, or a template that is
// attached to a foundation of another organization than the job.
const (
	jobErrorReadJobTemplate            = "get the template of the job"
	jobErrorReadTemplateFoundation     = "get the foundation of the job's template"
	jobErrorReadTemplateOutputs        = "get the outputs of the foundation of the job's template"
	jobErrorTemplateFoundationOtherOrg = "the job's template is attached to a foundation of another organization"
)

// The names of the template jobs, as the foundation line names them.
const (
	templateJobNameImport = "import"
	templateJobNameDryRun = "dry-run"
)

// templateJobFoundation reads what the job of a template version import or
// dry-run carries of the foundation that the job's template is attached to.
// A job with no template, or whose template is deleted or attached to no
// foundation, carries none. jobName names the job in the line. For a daemon
// below provisionerd API version 1.21 the job carries the foundation and no
// outputs. When a read fails, jobError is the error that the job ends with,
// and err is the error behind it.
func (s *server) templateJobFoundation(ctx context.Context, job database.ProvisionerJob, templateID uuid.NullUUID, jobName string) (result jobFoundation, jobError string, err error) {
	if !templateID.Valid {
		return jobFoundation{}, "", nil
	}
	template, err := s.Database.GetTemplateByID(ctx, templateID.UUID)
	if err != nil {
		return jobFoundation{}, jobErrorReadJobTemplate, xerrors.Errorf("get template %s: %w", templateID.UUID, err)
	}
	if template.Deleted || !template.FoundationID.Valid {
		return jobFoundation{}, "", nil
	}
	foundation, err := s.Database.GetFoundationByID(ctx, template.FoundationID.UUID)
	if err != nil {
		return jobFoundation{}, jobErrorReadTemplateFoundation, xerrors.Errorf("get foundation %s: %w", template.FoundationID.UUID, err)
	}
	if foundation.OrganizationID != job.OrganizationID {
		return jobFoundation{}, jobErrorTemplateFoundationOtherOrg, xerrors.Errorf("foundation %s is of organization %s, and job %s of organization %s",
			foundation.ID, foundation.OrganizationID, job.ID, job.OrganizationID)
	}
	result = jobFoundation{id: foundation.ID.String(), name: foundation.Name}
	if !daemonSupportsFoundations(s.apiVersion) {
		result.logLine = fmt.Sprintf("Foundation %q: the provisioner daemon does not support foundations. This %s gets no outputs.", foundation.Name, jobName)
		return result, "", nil
	}
	outputs, err := foundations.ReadTemplateJobOutputs(ctx, s.Database, foundation)
	if err != nil {
		return jobFoundation{}, jobErrorReadTemplateOutputs, xerrors.Errorf("read the outputs of foundation %s: %w", foundation.ID, err)
	}
	result.outputs = outputs.Outputs
	result.logLine = templateJobFoundationLine(foundation.Name, jobName, outputs)
	return result, "", nil
}

// templateJobFoundationLine returns the line for the log of a template job
// that gets the outputs from the foundation with the given name.
func templateJobFoundationLine(name, jobName string, outputs foundations.TemplateJobOutputs) string {
	switch {
	case outputs.BuildNumber == 0:
		return fmt.Sprintf("Foundation %q: this %s gets no outputs.", name, jobName)
	case !outputs.Applied && len(outputs.Outputs) == 0:
		return fmt.Sprintf("Foundation %q: the foundation has no applied build, and build %d stores no outputs.", name, outputs.BuildNumber)
	case !outputs.Applied:
		return fmt.Sprintf("Foundation %q: the foundation has no applied build. Using the outputs of build %d with empty values.", name, outputs.BuildNumber)
	case len(outputs.Outputs) == 0:
		return fmt.Sprintf("Foundation %q: build %d stores no outputs.", name, outputs.BuildNumber)
	case slices.ContainsFunc(outputs.Outputs, (*sdkproto.FoundationOutput).GetSensitive):
		return fmt.Sprintf("Foundation %q: using the outputs of build %d. Sensitive outputs have empty values.", name, outputs.BuildNumber)
	default:
		return fmt.Sprintf("Foundation %q: using the outputs of build %d.", name, outputs.BuildNumber)
	}
}
