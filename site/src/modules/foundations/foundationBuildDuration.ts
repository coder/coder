import type { FoundationBuild } from "#/api/typesGenerated";
import { humanDurationShort } from "#/utils/time";

/** How long a build's job ran, such as "9s", once it has finished. */
export const foundationBuildDuration = (
	build: FoundationBuild,
): string | undefined => {
	const { started_at, completed_at } = build.job;
	if (!started_at || !completed_at) {
		return undefined;
	}
	return humanDurationShort(
		new Date(completed_at).getTime() - new Date(started_at).getTime(),
	);
};
