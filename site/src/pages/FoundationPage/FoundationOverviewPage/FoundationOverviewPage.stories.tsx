import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationBuildKey,
	foundationKey,
	foundationVersionKey,
	overviewFoundationBuildsKey,
} from "#/api/queries/foundations";
import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationApplyBuildOfLatestVersion,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationVersion,
	MockFoundationWithoutVersion,
	MockNeverAppliedFoundation,
	MockUnprotectedFoundation,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationOverviewPage from "./FoundationOverviewPage";

const now = new Date("2026-12-16T12:00:00Z");
const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationOverviewPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: { pathParams: { organization, foundation: name } },
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				<FoundationOverviewPage now={now} />,
			),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

export const Applied: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationPlanBuild, MockFoundationApplyBuild],
			},
			{
				key: foundationBuildKey(organization, name, MockFoundationPlanBuild.id),
				data: MockFoundationPlanBuild,
			},
		],
	},
};

export const NeverAppliedWithVersion: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockNeverAppliedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationPlanBuild],
			},
			{
				key: foundationBuildKey(organization, name, MockFoundationPlanBuild.id),
				data: MockFoundationPlanBuild,
			},
		],
	},
};

const mockFoundationWithNoVersion: Foundation = {
	...MockFoundationWithoutVersion,
	templates: undefined,
};

export const NeverAppliedWithNoVersion: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithNoVersion,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{ key: overviewFoundationBuildsKey(organization, name), data: [] },
		],
	},
};

const mockFailedFoundation: Foundation = {
	...MockFoundation,
	status: "failed",
	state_may_be_incomplete: true,
};
const mockFailedApplyBuild: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	updated_at: "2026-12-16T11:59:40Z",
	last_heartbeat_at: "2026-12-16T11:59:40Z",
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "failed",
		error: "Terraform was killed.",
		error_code: "TERRAFORM_KILLED",
		completed_at: "2026-12-16T11:59:40Z",
	},
};
const mockStalePlanBuild: FoundationBuild = {
	...MockFoundationPlanBuild,
	plan_review: { can_apply: false, blocked_reason: "stale", templates: [] },
};

export const FailedWithStateNote: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: mockFailedFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [
					mockFailedApplyBuild,
					MockFoundationPlanBuild,
					MockFoundationApplyBuild,
				],
			},
			{
				key: foundationBuildKey(organization, name, MockFoundationPlanBuild.id),
				data: mockStalePlanBuild,
			},
		],
	},
};

const mockApplyBuildWithoutState: FoundationBuild = {
	...mockFailedApplyBuild,
	job: { ...mockFailedApplyBuild.job, status: "succeeded", error: undefined },
};
const mockStateNotStoredFoundation: Foundation = {
	...MockFoundation,
	state_may_be_incomplete: true,
	applied_build_id: mockApplyBuildWithoutState.id,
};

export const StateNotStored: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockStateNotStoredFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					mockApplyBuildWithoutState.id,
				),
				data: mockApplyBuildWithoutState,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [mockApplyBuildWithoutState, MockFoundationPlanBuild],
			},
		],
	},
};

const mockSucceededDestroyBuild: FoundationBuild = {
	...MockFoundationApplyBuildOfLatestVersion,
	id: "test-foundation-build-17",
	build_number: 17,
	action: "destroy",
	created_at: "2026-12-16T11:50:00Z",
	job: {
		...MockFoundationApplyBuild.job,
		completed_at: "2026-12-16T11:50:30Z",
	},
};
const mockDestroyedFoundation: Foundation = {
	...MockFoundation,
	status: "destroyed",
	applied_build_id: undefined,
	state_build_id: mockSucceededDestroyBuild.id,
	outputs: undefined,
};

export const Destroyed: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: mockDestroyedFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [mockSucceededDestroyBuild, MockFoundationApplyBuild],
			},
		],
	},
};

const mockPendingDestroyBuild: FoundationBuild = {
	...mockSucceededDestroyBuild,
	updated_at: "2026-12-16T11:59:30Z",
	last_heartbeat_at: undefined,
	job: {
		...mockSucceededDestroyBuild.job,
		status: "pending",
		worker_id: undefined,
		worker_name: undefined,
		started_at: undefined,
		completed_at: undefined,
		queue_position: 1,
		queue_size: 1,
	},
};
const mockDestroyingFoundation: Foundation = {
	...MockFoundation,
	applied_build_id: undefined,
	in_progress_build_id: mockPendingDestroyBuild.id,
	outputs: undefined,
};

export const DestroyWaitingForProvisioner: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockDestroyingFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, mockPendingDestroyBuild.id),
				data: mockPendingDestroyBuild,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [mockPendingDestroyBuild, MockFoundationApplyBuild],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockResolvedValue(
			mockPendingDestroyBuild,
		);
	},
};

const mockFoundationInProgress: Foundation = {
	...MockFoundation,
	in_progress_build_id: MockFoundationRunningApplyBuild.id,
};

export const InProgress: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationInProgress,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuild,
			},
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationRunningApplyBuild.id,
				),
				data: MockFoundationRunningApplyBuild,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [
					MockFoundationRunningApplyBuild,
					MockFoundationPlanBuild,
					MockFoundationApplyBuild,
				],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockResolvedValue(
			MockFoundationRunningApplyBuild,
		);
	},
};

export const DestroyProtectionOff: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockUnprotectedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuildOfLatestVersion,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationApplyBuildOfLatestVersion],
			},
		],
	},
};

const mockFoundationWithStructuredOutputs: Foundation = {
	...MockFoundation,
	outputs: [
		{ name: "registry_token", type: "string", sensitive: true },
		{
			name: "node_pools",
			type: ["list", "string"],
			sensitive: false,
			value: ["general", "gpu"],
		},
		{
			name: "egress",
			type: ["object", { cidr: "string", ports: ["list", "number"] }],
			sensitive: false,
			value: { cidr: "10.0.0.0/16", ports: [443, 6443] },
		},
		{ name: "replicas", type: "number", sensitive: false, value: 3 },
	],
};

export const SensitiveAndStructuredOutputs: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithStructuredOutputs,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuildOfLatestVersion,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationApplyBuildOfLatestVersion],
			},
		],
	},
};

const mockFoundationWithNoOutputs: Foundation = {
	...MockFoundation,
	outputs: [],
};

export const AppliedWithNoOutputs: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithNoOutputs,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuildOfLatestVersion,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationApplyBuildOfLatestVersion],
			},
		],
	},
};

const mockFoundationWithDetachedTemplate: Foundation = {
	...MockFoundation,
	templates: [
		...(MockFoundation.templates ?? []),
		{
			id: "test-template-legacy-dev",
			name: "legacy-dev",
			attached: false,
			dependent_workspaces: 4,
			running_workspaces: 3,
			stopped_workspaces: 1,
			active_builds: 0,
		},
	],
};

export const TemplateNotAttached: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithDetachedTemplate,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuildOfLatestVersion,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationApplyBuildOfLatestVersion],
			},
		],
	},
};

const mockFoundationWithNoTemplates: Foundation = {
	...MockFoundation,
	templates: undefined,
};

export const NoTemplates: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithNoTemplates,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(
					organization,
					name,
					MockFoundationApplyBuild.id,
				),
				data: MockFoundationApplyBuildOfLatestVersion,
			},
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationApplyBuildOfLatestVersion],
			},
		],
	},
};

export const Loading: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundation").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadingDetails: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockReturnValue(
			new Promise(() => {}),
		);
		spyOn(API.experimental, "getFoundationBuilds").mockReturnValue(
			new Promise(() => {}),
		);
		spyOn(API.experimental, "getFoundationVersion").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundation").mockRejectedValue(
			mockApiError({ message: "Unable to read the foundation." }),
		);
	},
};

export const DetailsLoadError: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(organization, name, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: overviewFoundationBuildsKey(organization, name),
				data: [MockFoundationPlanBuild, MockFoundationApplyBuild],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockRejectedValue(
			mockApiError({ message: "Unable to read the applied build." }),
		);
	},
};
