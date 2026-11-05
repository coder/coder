import type { ProvisionerDaemon, Template } from "#/api/typesGenerated";
import {
	foundationRequiredAPIMinor,
	hasFoundationCapableWorkspaceDaemon,
} from "#/modules/foundations/provisionerWarnings";
import { ProvisionerAlert } from "#/modules/provisioners/ProvisionerAlert";
import { AdvisoryErrorAlert } from "./AdvisoryErrorAlert";

/** The provisioner daemons that would run a template's workspace builds. */
export type WorkspaceProvisioners = {
	/**
	 * The job tags of the template's active version. Undefined while they
	 * load, when they failed to load, or when the user cannot list daemons.
	 */
	tags: Record<string, string> | undefined;
	/**
	 * The daemons whose tags match. Undefined while they load, when they
	 * failed to load, or when the user cannot list them.
	 */
	daemons: readonly ProvisionerDaemon[] | undefined;
	error: unknown;
};

type WorkspaceProvisionerAlertProps = WorkspaceProvisioners & {
	template: Template;
};

/**
 * Warns when no daemon can run the template's workspace builds with a
 * foundation's outputs, which need a newer provisioner API than builds
 * without one.
 */
export const WorkspaceProvisionerAlert: React.FC<
	WorkspaceProvisionerAlertProps
> = ({ template, tags, daemons, error }) => {
	if (error) {
		return (
			<AdvisoryErrorAlert
				title="Could not check the provisioners for this template's workspace builds"
				error={error}
			/>
		);
	}
	if (
		!tags ||
		!daemons ||
		hasFoundationCapableWorkspaceDaemon(template, daemons)
	) {
		return null;
	}
	return (
		<ProvisionerAlert
			severity="warning"
			title="No compatible provisioner for this template's workspace builds"
			detail={`No connected provisioner daemon with these tags runs this template's workspace builds and reports API version 1.${foundationRequiredAPIMinor} or later. While the template is attached to a foundation, its workspace builds, including autostop, stay pending until one connects.`}
			tags={tags}
		/>
	);
};
