import type { FoundationBuild } from "#/api/typesGenerated";

/**
 * Names a build, such as "Plan #14", "Destroy plan #16", "State push #18" or
 * "Apply #12".
 */
export const foundationBuildName = (
	build: Pick<
		FoundationBuild,
		"action" | "plan_mode" | "has_state" | "build_number"
	>,
): string => {
	return `${foundationBuildKind(build)} #${build.build_number}`;
};

const foundationBuildKind = (
	build: Pick<FoundationBuild, "action" | "plan_mode" | "has_state">,
): string => {
	switch (build.action) {
		case "plan":
			if (build.has_state) {
				return "State push";
			}
			return build.plan_mode === "destroy" ? "Destroy plan" : "Plan";
		case "apply":
			return "Apply";
		case "destroy":
			return "Destroy";
	}
};
