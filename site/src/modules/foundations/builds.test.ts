import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationBuild,
	MockFoundationPlanBuild,
	MockTemplate,
} from "#/testHelpers/entities";
import { isPlanApplicable } from "./builds";

const mockOtherTemplate = {
	...MockFoundation.templates[0],
	id: "test-other-template",
	name: "gpu-workspaces",
};

describe("isPlanApplicable", () => {
	it.each<[string, FoundationBuild, Foundation, boolean]>([
		[
			"a succeeded Plan against the current state",
			MockFoundationPlanBuild,
			MockFoundation,
			true,
		],
		["a build that is not a Plan", MockFoundationBuild, MockFoundation, false],
		[
			"a Plan that has not succeeded",
			{
				...MockFoundationPlanBuild,
				job: { ...MockFoundationPlanBuild.job, status: "running" },
			},
			MockFoundation,
			false,
		],
		[
			"a Plan against older state",
			MockFoundationPlanBuild,
			{ ...MockFoundation, state_build_id: "test-newer-state-build" },
			false,
		],
		[
			"a Plan before a template was attached",
			MockFoundationPlanBuild,
			{
				...MockFoundation,
				templates: [
					...MockFoundation.templates,
					{ ...mockOtherTemplate, associated: true, in_last_apply: false },
				],
			},
			false,
		],
		[
			"a Plan before a template was detached",
			MockFoundationPlanBuild,
			{
				...MockFoundation,
				templates: MockFoundation.templates.map((template) => ({
					...template,
					associated: false,
				})),
			},
			false,
		],
		[
			"a Plan with an attached template the user cannot read",
			{
				...MockFoundationPlanBuild,
				template_ids: [MockTemplate.id, "test-unreadable-template"],
			},
			MockFoundation,
			true,
		],
	])("decides applicability for %s", (_, build, foundation, applicable) => {
		expect(isPlanApplicable(build, foundation)).toBe(applicable);
	});
});
