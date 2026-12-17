import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";

/** An Apply or Destroy that a provisioner took and that has finished. */
const isFinishedApplyOrDestroy = (build: FoundationBuild) =>
	build.action !== "plan" &&
	Boolean(build.job.worker_id) &&
	!isActiveFoundationBuild(build);

/**
 * Whether a build's result is still the foundation's, or a newer build
 * replaced it.
 */
export type ResultStanding = "current" | "superseded" | "unknown";

/**
 * Whether an Apply or Destroy is the foundation's current result: its applied
 * build, or the newest finished Apply or Destroy. Unknown when that needs the
 * builds and they are not read, and while a newer Destroy has not finished.
 *
 * @param builds The first page of the foundation's builds, newest first
 */
export const resultStanding = (
	foundation: Foundation,
	build: FoundationBuild,
	builds: readonly FoundationBuild[] | undefined,
): ResultStanding => {
	if (foundation.applied_build_id === build.id) {
		return "current";
	}
	if (!builds) {
		return "unknown";
	}
	const isDestroyWaiting = builds.some(
		(other) =>
			other.action === "destroy" &&
			other.build_number > build.build_number &&
			isActiveFoundationBuild(other),
	);
	if (isDestroyWaiting) {
		return "unknown";
	}
	return builds.find(isFinishedApplyOrDestroy)?.id === build.id
		? "current"
		: "superseded";
};

/**
 * Whether the foundation's failed status still comes from this build: no
 * newer Apply or Destroy that a provisioner took has finished. Unknown when
 * that needs the builds and they are not read.
 *
 * @param builds The first page of the foundation's builds, newest first
 */
export const failureStanding = (
	foundation: Foundation,
	build: FoundationBuild,
	builds: readonly FoundationBuild[] | undefined,
): ResultStanding => {
	if (foundation.status !== "failed") {
		return "superseded";
	}
	if (!builds) {
		return "unknown";
	}
	const isSuperseded = builds.some(
		(other) =>
			other.build_number > build.build_number &&
			isFinishedApplyOrDestroy(other),
	);
	return isSuperseded ? "superseded" : "current";
};
