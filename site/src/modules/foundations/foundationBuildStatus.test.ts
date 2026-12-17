import type { FoundationBuild } from "#/api/typesGenerated";
import { MockFoundationApplyBuild } from "#/testHelpers/foundations";
import { foundationBuildStatusText } from "./foundationBuildStatus";

const now = new Date("2026-12-16T12:00:00Z");

describe("foundationBuildStatusText", () => {
	it.each<[string, FoundationBuild, string]>([
		[
			"a destroy waiting for a provisioner",
			{
				...MockFoundationApplyBuild,
				action: "destroy",
				job: {
					...MockFoundationApplyBuild.job,
					status: "pending",
					worker_id: undefined,
				},
			},
			"Waiting for a provisioner. Workspace starts get no outputs from the moment it was created.",
		],
		[
			"a running build a provisioner picked up",
			{
				...MockFoundationApplyBuild,
				last_heartbeat_at: "2026-12-16T11:58:00Z",
				job: { ...MockFoundationApplyBuild.job, status: "running" },
			},
			"Running. Provisioner last heard from 2 minutes ago.",
		],
		[
			"a build whose cancel was requested",
			{
				...MockFoundationApplyBuild,
				job: { ...MockFoundationApplyBuild.job, status: "canceling" },
			},
			"Cancel requested.",
		],
	])("describes %s", (_, build, expected) => {
		expect(foundationBuildStatusText(build, now)).toBe(expected);
	});
});
