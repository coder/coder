package provisionerjobs

import (
	"encoding/json"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/pubsub"
)

const EventJobPosted = "provisioner_job_posted"

type JobPosting struct {
	OrganizationID  uuid.UUID                `json:"organization_id"`
	ProvisionerType database.ProvisionerType `json:"type"`
	Tags            map[string]string        `json:"tags"`
	// JobType is empty in postings from replicas that predate job type
	// routing.
	JobType          database.ProvisionerJobType `json:"job_type,omitempty"`
	RequiredAPIMinor int32                       `json:"required_api_minor,omitempty"`
}

func PostJob(ps pubsub.Pubsub, job database.ProvisionerJob) error {
	msg, err := json.Marshal(JobPosting{
		OrganizationID:   job.OrganizationID,
		ProvisionerType:  job.Provisioner,
		Tags:             job.Tags,
		JobType:          job.Type,
		RequiredAPIMinor: job.RequiredAPIMinor,
	})
	if err != nil {
		return xerrors.Errorf("marshal job posting: %w", err)
	}
	err = ps.Publish(EventJobPosted, msg)
	return err
}
