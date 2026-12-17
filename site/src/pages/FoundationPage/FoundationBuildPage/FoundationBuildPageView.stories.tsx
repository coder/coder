import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	reactRouterNestedAncestors,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { foundationBuildKey, foundationKey } from "#/api/queries/foundations";
import { templateFilesKey } from "#/api/queries/templates";
import type {
	FoundationBuild,
	FoundationPlanReview,
} from "#/api/typesGenerated";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationApplyLogs,
	MockFoundationDestroyPlanBuild,
	MockFoundationFiles,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationPlanLogs,
	MockFoundationRunningApplyBuild,
	MockFoundationRunningPlanBuild,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { FoundationBuildPageView } from "./FoundationBuildPageView";

const now = new Date("2026-12-16T12:00:00Z");
const organization = MockOrganization.name;
const name = MockFoundation.name;

const mockPermissions: FoundationPermissions = {
	canUpdateFoundation: true,
	canApplyFoundation: true,
	canDeleteFoundation: true,
	canAttachFoundation: true,
};

const meta: Meta<typeof FoundationBuildPageView> = {
	title: "pages/FoundationPage/FoundationBuildPageView",
	component: FoundationBuildPageView,
	decorators: [withDashboardProvider, withAuthProvider],
	args: {
		organizationName: organization,
		foundationName: name,
		builds: [],
		error: undefined,
		version: { data: MockFoundationVersion, error: null },
		logsFailed: false,
		tabs: ["changes", "files", "logs"],
		tab: "changes",
		canCancel: true,
		isCanceling: false,
		onCancel: fn(),
		onForceCancel: fn(),
		canPlanAgain: true,
		isPlanning: false,
		onPlanAgain: fn(),
		now,
	},
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
		reactRouter: reactRouterParameters({
			location: {
				pathParams: { organization, foundation: name, buildNumber: "14" },
			},
			routing: reactRouterNestedAncestors({ path: "builds/:buildNumber" }, [
				{
					path: "/foundations/:organization/:foundation",
					element: <FoundationLayout />,
				},
			]),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationBuildPageView>;

const mockStaleReview: FoundationPlanReview = {
	...MockFoundationPlanBuild.plan_review,
	templates: MockFoundation.templates ?? [],
	can_apply: false,
	blocked_reason: "stale",
};

const mockStalePlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	plan_review: mockStaleReview,
};

export const RunningPlan: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		tab: "logs",
		logs: MockFoundationPlanLogs.slice(0, 4),
	},
};

export const LogsFailed: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		tab: "logs",
		logs: [],
		logsFailed: true,
	},
};

export const QueuedPlan: Story = {
	args: {
		build: {
			...MockFoundationRunningPlanBuild,
			last_heartbeat_at: undefined,
			job: {
				...MockFoundationRunningPlanBuild.job,
				status: "pending",
				worker_id: undefined,
				started_at: undefined,
			},
		},
		tab: "logs",
		logs: undefined,
	},
};

const cancelingApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-15",
	build_number: 15,
	foundation_version_id: MockFoundationVersion.id,
	foundation_version_name: MockFoundationVersion.name,
	plan_build_id: MockFoundationPlanBuild.id,
	created_at: "2026-12-16T11:59:58Z",
	last_heartbeat_at: "2026-12-16T11:59:50Z",
	job: {
		...MockFoundationApplyBuild.job,
		status: "canceling",
		started_at: "2026-12-16T11:59:58Z",
		completed_at: undefined,
	},
};

export const CancelingApply: Story = {
	args: {
		build: cancelingApply,
		tabs: ["logs"],
		tab: "logs",
		logs: MockFoundationApplyLogs.slice(0, 2),
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: mockPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: cancelingApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

export const ForceCancelDialog: Story = {
	args: CancelingApply.args,
	parameters: CancelingApply.parameters,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Force cancel" }),
		);
	},
};

export const SucceededApply: Story = {
	args: {
		build: {
			...cancelingApply,
			job: {
				...cancelingApply.job,
				status: "succeeded",
				completed_at: "2026-12-16T11:59:59Z",
			},
		},
		tabs: ["logs"],
		tab: "logs",
		logs: MockFoundationApplyLogs,
	},
};

export const SucceededPlan: Story = {
	args: {
		build: MockFoundationPlanBuild,
		logs: MockFoundationPlanLogs,
	},
};

export const PlanFiles: Story = {
	args: {
		build: MockFoundationPlanBuild,
		tab: "files",
		logs: MockFoundationPlanLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: templateFilesKey(MockFoundationVersion.file_id),
				data: MockFoundationFiles,
			},
		],
	},
};

const mockFailedPlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-16",
	build_number: 16,
	foundation_version_name: "bold-hopper",
	initiator_name: MockUserMember.username,
	created_at: "2026-12-16T11:59:00Z",
	job: {
		...MockFoundationPlanBuild.job,
		status: "failed",
		error: [
			"Error: Instance cannot be destroyed",
			"",
			"Resource kubernetes_namespace.workspaces has lifecycle.prevent_destroy set,",
			"but the plan calls for this resource to be destroyed.",
		].join("\n"),
		created_at: "2026-12-16T11:59:00Z",
		started_at: "2026-12-16T11:59:00Z",
		completed_at: "2026-12-16T11:59:07Z",
	},
	plan_summary: {
		resource_changes: [
			{
				address: "kubernetes_namespace.workspaces",
				actions: ["delete", "create"],
			},
		],
		output_changes: [],
	},
	plan_diff: [
		"  # kubernetes_namespace.workspaces must be replaced",
		'-/+ resource "kubernetes_namespace" "workspaces" {',
		'      ~ id = "coder-workspaces" -> (known after apply)',
		"      ~ metadata {",
		'          ~ name = "coder-workspaces" -> "coder-dev" # forces replacement',
		"            # (4 unchanged attributes hidden)",
		"        }",
		"    }",
		"",
		"Plan: 1 to add, 0 to change, 1 to destroy.",
	].join("\n"),
	plan_review: undefined,
};

export const FailedPlan: Story = {
	args: {
		build: mockFailedPlan,
		logs: MockFoundationPlanLogs,
	},
};

export const FailedPlanWithoutSummary: Story = {
	args: {
		build: {
			...mockFailedPlan,
			job: {
				...mockFailedPlan.job,
				error:
					'Error: Unsupported argument: An argument named "egres" is not expected here.',
			},
			plan_summary: undefined,
			plan_diff: undefined,
		},
		tab: "logs",
		logs: MockFoundationPlanLogs.slice(0, 2),
	},
};

export const FailedPlanWithoutSummaryChanges: Story = {
	args: { ...FailedPlanWithoutSummary.args, tab: "changes" },
};

export const CanceledPlan: Story = {
	args: {
		build: {
			...mockFailedPlan,
			job: { ...mockFailedPlan.job, status: "canceled", error: undefined },
			plan_summary: undefined,
			plan_diff: undefined,
		},
		tab: "logs",
		logs: MockFoundationPlanLogs.slice(0, 2),
	},
};

export const StalePlan: Story = {
	args: {
		build: mockStalePlan,
		logs: MockFoundationPlanLogs,
	},
};

export const BlockedByDestroyProtection: Story = {
	args: {
		build: {
			...MockFoundationPlanBuild,
			plan_review: { ...mockStaleReview, blocked_reason: "destroy_protection" },
		},
		logs: MockFoundationPlanLogs,
	},
};

export const AppliedPlan: Story = {
	args: {
		build: mockStalePlan,
		builds: [
			{
				...MockFoundationRunningApplyBuild,
				job: {
					...MockFoundationRunningApplyBuild.job,
					status: "succeeded",
					completed_at: "2026-12-16T11:59:08Z",
				},
			},
			MockFoundationPlanBuild,
		],
		logs: MockFoundationPlanLogs,
	},
};

const mockCanceledApplyOfPlan: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "canceled",
		completed_at: "2026-12-16T11:59:08Z",
	},
};

export const PlanThatCanApplyAfterCanceledApply: Story = {
	args: {
		build: MockFoundationPlanBuild,
		builds: [mockCanceledApplyOfPlan, MockFoundationPlanBuild],
		logs: MockFoundationPlanLogs,
	},
};

export const DestroyPlan: Story = {
	args: {
		build: MockFoundationDestroyPlanBuild,
		logs: MockFoundationPlanLogs,
	},
};

export const PlanChangingOutputs: Story = {
	args: {
		build: {
			...MockFoundationPlanBuild,
			plan_summary: {
				resource_changes: [
					{ address: "kubernetes_service.mirror", actions: ["create"] },
					{
						address: "kubernetes_network_policy.egress",
						actions: ["update"],
					},
				],
				output_changes: [
					{
						name: "namespace",
						actions: ["no-op"],
						after_unknown: false,
						sensitive: false,
					},
					{
						name: "mirror_endpoint",
						actions: ["create"],
						after_unknown: true,
						sensitive: false,
					},
					{
						name: "registry_token",
						actions: ["update"],
						after_unknown: false,
						sensitive: true,
					},
				],
			},
		},
		logs: MockFoundationPlanLogs,
	},
};
