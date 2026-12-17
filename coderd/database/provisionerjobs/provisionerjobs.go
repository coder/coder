package provisionerjobs

import (
	"encoding/json"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/provisionersdk"
)

const EventJobPosted = "provisioner_job_posted"

type JobPosting struct {
	OrganizationID  uuid.UUID                `json:"organization_id"`
	ProvisionerType database.ProvisionerType `json:"type"`
	Tags            map[string]string        `json:"tags"`
}

func PostJob(ps pubsub.Pubsub, job database.ProvisionerJob) error {
	msg, err := json.Marshal(JobPosting{
		OrganizationID:  job.OrganizationID,
		ProvisionerType: job.Provisioner,
		Tags:            job.Tags,
	})
	if err != nil {
		return xerrors.Errorf("marshal job posting: %w", err)
	}
	err = ps.Publish(EventJobPosted, msg)
	return err
}

// PublishEndOfLogs tells the followers of a job's logs that the job has
// completed. A follower waits for this message, so whatever completes a job
// has to publish it.
func PublishEndOfLogs(ps pubsub.Pubsub, jobID uuid.UUID) error {
	msg, err := json.Marshal(provisionersdk.ProvisionerJobLogsNotifyMessage{EndOfLogs: true})
	if err != nil {
		return xerrors.Errorf("marshal end of logs: %w", err)
	}
	return ps.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), msg)
}
