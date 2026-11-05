import type {
	Foundation,
	ProvisionerDaemon,
	ProvisionerJobType,
	Template,
} from "#/api/typesGenerated";

/**
 * The provisioner API minor version that foundation builds, and workspace
 * builds of templates attached to a foundation, require. Keep in sync with
 * RequiredAPIMinor in coderd/foundation.
 */
export const foundationRequiredAPIMinor = 21;

/** Returns a foundation's build job tags as provisionersdk.MutateTags stores them. */
export const foundationJobTags = (
	tags: Record<string, string>,
): Record<string, string> => {
	const jobTags: Record<string, string> = {};
	for (const [key, value] of Object.entries(tags)) {
		if (value !== "") {
			jobTags[key] = value;
		}
	}
	jobTags.scope = "organization";
	jobTags.owner = "";
	return jobTags;
};

const acceptsJobType = (
	daemon: ProvisionerDaemon,
	jobType: ProvisionerJobType,
): boolean =>
	daemon.job_types.length === 0 || daemon.job_types.includes(jobType);

/**
 * Parses the minor version the same way the server does when it routes jobs
 * with a minimum API version. A value that does not parse counts as 0.
 */
const apiMinorVersion = (apiVersion: string): number => {
	const match = /^[0-9]+\.([0-9]{1,9})$/.exec(apiVersion);
	return match ? Number.parseInt(match[1], 10) : 0;
};

type FoundationProvisionerWarnings = {
	/**
	 * Daemons that run this foundation's builds and also acquire template or
	 * workspace jobs, so template code could run with the foundation's
	 * credentials.
	 */
	sharedDaemons: ProvisionerDaemon[];
	/**
	 * True when no matching daemon reports the API version foundation builds
	 * require, so no daemon can acquire them.
	 */
	noCompatibleDaemon: boolean;
};

/**
 * Checks the daemons whose tags match the foundation's build jobs, as returned
 * by the provisioner daemons endpoint for foundationJobTags, for the two pool
 * problems a foundation can have.
 */
export const getFoundationProvisionerWarnings = (
	foundation: Pick<Foundation, "provisioner">,
	tagMatchingDaemons: readonly ProvisionerDaemon[],
): FoundationProvisionerWarnings => {
	const foundationDaemons = tagMatchingDaemons.filter(
		(daemon) =>
			daemon.provisioners.includes(foundation.provisioner) &&
			acceptsJobType(daemon, "foundation_build"),
	);
	return {
		sharedDaemons: foundationDaemons.filter(
			(daemon) =>
				daemon.job_types.length === 0 ||
				daemon.job_types.some((jobType) => jobType !== "foundation_build"),
		),
		noCompatibleDaemon: !foundationDaemons.some(
			(daemon) =>
				apiMinorVersion(daemon.api_version) >= foundationRequiredAPIMinor,
		),
	};
};

/**
 * Returns whether any daemon can run the template's workspace builds while it
 * is attached to a foundation. Pass the daemons the provisioner daemons
 * endpoint returns for the job tags of the template's active version.
 */
export const hasFoundationCapableWorkspaceDaemon = (
	template: Pick<Template, "provisioner">,
	tagMatchingDaemons: readonly ProvisionerDaemon[],
): boolean =>
	tagMatchingDaemons.some(
		(daemon) =>
			daemon.provisioners.includes(template.provisioner) &&
			acceptsJobType(daemon, "workspace_build") &&
			apiMinorVersion(daemon.api_version) >= foundationRequiredAPIMinor,
	);
