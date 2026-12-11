package provisionerdserver

import (
	"slices"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
)

// DaemonJobTypes returns the job types that a provisioner daemon accepts,
// from the ones it declared. A daemon that declared none accepts
// codersdk.DefaultProvisionerDaemonJobTypes. The list is in the order of the
// enum, so that daemons that declare the same job types store the same
// list. A declared value that is not a job type is an error.
func DaemonJobTypes(declared []string) ([]database.ProvisionerJobType, error) {
	if len(declared) == 0 {
		declared = slice.ToStrings(codersdk.DefaultProvisionerDaemonJobTypes())
	}
	for _, jobType := range declared {
		if !database.ProvisionerJobType(jobType).Valid() {
			return nil, xerrors.Errorf("unknown job type %q", jobType)
		}
	}
	jobTypes := make([]database.ProvisionerJobType, 0, len(declared))
	for _, jobType := range database.AllProvisionerJobTypeValues() {
		if slices.Contains(declared, string(jobType)) {
			jobTypes = append(jobTypes, jobType)
		}
	}
	return jobTypes, nil
}
