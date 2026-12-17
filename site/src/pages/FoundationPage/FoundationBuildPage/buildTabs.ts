import type { FoundationBuild } from "#/api/typesGenerated";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";

/** A sub-tab of a build's page, as the `tab` search parameter names it. */
export type FoundationBuildTab = "changes" | "files" | "logs" | "outputs";

/** The sub-tabs of a build's page, in order. */
export const foundationBuildTabs = (
	build: FoundationBuild,
): readonly FoundationBuildTab[] => {
	if (build.action === "plan") {
		return ["changes", "files", "logs"];
	}
	return build.action === "apply" && build.job.status === "succeeded"
		? ["logs", "changes", "outputs"]
		: ["logs", "changes"];
};

/**
 * The sub-tab to show: the one the user picked, else Logs while the build is
 * active or has no plan summary, and Changes after.
 *
 * @param picked The `tab` search parameter
 */
export const selectedFoundationBuildTab = (
	build: FoundationBuild,
	picked: string | null,
): FoundationBuildTab => {
	const tabs = foundationBuildTabs(build);
	const pickedTab = tabs.find((tab) => tab === picked);
	if (pickedTab) {
		return pickedTab;
	}
	return isActiveFoundationBuild(build) || !build.plan_summary
		? "logs"
		: "changes";
};
