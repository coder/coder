import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationKey,
	infiniteFoundationBuildsKey,
} from "#/api/queries/foundations";
import type { FoundationBuild } from "#/api/typesGenerated";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserMember,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationBuildsFirstPage,
	MockFoundationDestroyPlanBuild,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationRunningPlanBuild,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationBuildsPage from "./FoundationBuildsPage";

const now = new Date("2026-12-16T12:00:00Z");
const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationBuildsPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: { pathParams: { organization, foundation: name } },
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation/builds" },
				<FoundationBuildsPage now={now} />,
			),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

const mockRunningPlan: FoundationBuild = {
	...MockFoundationRunningPlanBuild,
	initiator_name: MockUserMember.username,
	created_at: "2026-12-16T11:59:45Z",
	job: {
		...MockFoundationRunningPlanBuild.job,
		started_at: "2026-12-16T11:59:46Z",
	},
};
const mockPendingDestroyPlan: FoundationBuild = {
	...MockFoundationDestroyPlanBuild,
	id: "test-foundation-build-21",
	build_number: 21,
	created_at: "2026-12-16T11:59:30Z",
	plan_summary: undefined,
	plan_diff: undefined,
	plan_review: undefined,
	job: {
		...MockFoundationDestroyPlanBuild.job,
		status: "pending",
		worker_id: undefined,
		started_at: undefined,
		completed_at: undefined,
	},
};
const mockCancelingApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-20",
	build_number: 20,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	created_at: "2026-12-16T11:59:20Z",
	job: {
		...MockFoundationApplyBuild.job,
		status: "canceling",
		started_at: "2026-12-16T11:59:21Z",
		completed_at: undefined,
	},
};
const mockCanceledPlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-19",
	build_number: 19,
	created_at: "2026-12-16T11:59:10Z",
	plan_summary: undefined,
	plan_review: undefined,
	job: {
		...MockFoundationPlanBuild.job,
		status: "canceled",
		started_at: "2026-12-16T11:59:11Z",
		completed_at: "2026-12-16T11:59:14Z",
	},
};
const mockStatePush: FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-18",
	build_number: 18,
	has_state: true,
	created_at: "2026-12-16T11:59:00Z",
	job: {
		...MockFoundationPlanBuild.job,
		started_at: "2026-12-16T11:59:00Z",
		completed_at: "2026-12-16T11:59:02Z",
	},
};
const mockFailedDestroy: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-17",
	build_number: 17,
	action: "destroy",
	created_at: "2026-12-16T11:58:50Z",
	job: {
		...MockFoundationApplyBuild.job,
		status: "failed",
		started_at: "2026-12-16T11:58:51Z",
		completed_at: "2026-12-16T11:59:21Z",
	},
};
const mockFailedPlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-16",
	build_number: 16,
	initiator_name: MockUserMember.username,
	created_at: "2026-12-16T11:58:40Z",
	job: {
		...MockFoundationPlanBuild.job,
		status: "failed",
		started_at: "2026-12-16T11:58:40Z",
		completed_at: "2026-12-16T11:58:47Z",
	},
};
const mockSucceededApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-15",
	build_number: 15,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	created_at: "2026-12-16T11:58:30Z",
	job: {
		...MockFoundationApplyBuild.job,
		started_at: "2026-12-16T11:58:30Z",
		completed_at: "2026-12-16T11:58:36Z",
	},
};
const mockUnknownApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-13",
	build_number: 13,
	created_at: "2026-12-14T12:00:00Z",
	job: { ...MockFoundationApplyBuild.job, status: "unknown" },
};

export const Builds: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: infiniteFoundationBuildsKey(organization, name),
				data: {
					pages: [
						[
							mockRunningPlan,
							mockPendingDestroyPlan,
							mockCancelingApply,
							mockCanceledPlan,
							mockStatePush,
							mockFailedDestroy,
							mockFailedPlan,
							mockSucceededApply,
							MockFoundationPlanBuild,
							mockUnknownApply,
							MockFoundationApplyBuild,
						],
					],
					pageParams: [0],
				},
			},
		],
	},
};

export const Empty: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: {
					...MockFoundation,
					status: "never_applied",
					applied_build_id: undefined,
					state_build_id: undefined,
				},
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: infiniteFoundationBuildsKey(organization, name),
				data: { pages: [[]], pageParams: [0] },
			},
		],
	},
};

export const Loading: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuilds").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuilds").mockRejectedValue(
			mockApiError({ message: "Unable to list the builds." }),
		);
	},
};

export const LoadMore: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: infiniteFoundationBuildsKey(organization, name),
				data: {
					pages: [MockFoundationBuildsFirstPage],
					pageParams: [0],
				},
			},
		],
	},
};
