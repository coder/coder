import type {
	Foundation,
	FoundationBuild,
	FoundationVersion,
} from "#/api/typesGenerated";

/** Labels a version by its name, such as "quiet-lovelace". */
export const foundationVersionLabel = (
	version: Pick<FoundationVersion, "name">,
): string => {
	return version.name;
};

/** The ID of the foundation's latest version, if it has one. */
export const latestFoundationVersionId = (
	foundation: Foundation,
): string | undefined => {
	return foundation.latest_version_id;
};

/** Whether the latest version is not the version of the applied build. */
export const hasUnappliedVersion = (
	foundation: Foundation,
	appliedBuild: FoundationBuild,
): boolean => {
	const latestVersionId = latestFoundationVersionId(foundation);
	return (
		latestVersionId !== undefined &&
		latestVersionId !== appliedBuild.foundation_version_id
	);
};
