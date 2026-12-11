package provisionerdserver

import (
	"slices"

	"storj.io/drpc/drpcmanager"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
)

// DRPCOptions returns the options of coderd's end of the connection to a
// provisioner daemon that accepts the job types. coderd reads a message of
// up to drpcsdk.MaxProvisionerMessageSize from a daemon that accepts
// foundation builds, and of up to drpcsdk.MaxMessageSize from any other.
func DRPCOptions(jobTypes []database.ProvisionerJobType) drpcmanager.Options {
	if slices.Contains(jobTypes, database.ProvisionerJobTypeFoundationBuild) {
		return drpcsdk.ProvisionerDRPCOptions()
	}
	return drpcsdk.DefaultDRPCOptions(nil)
}
