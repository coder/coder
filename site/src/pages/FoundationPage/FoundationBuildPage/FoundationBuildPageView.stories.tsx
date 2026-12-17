import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	reactRouterNestedAncestors,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { foundationBuildKey, foundationKey } from "#/api/queries/foundations";
import { templateFilesKey } from "#/api/queries/templates";
import type {
	Foundation,
	FoundationBuild,
	FoundationPlanReview,
} from "#/api/typesGenerated";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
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
	MockFoundationApplyLogs,
	MockFoundationDestroyLogs,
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

const meta: Meta<typeof FoundationBuildPageView> = {
	title: "pages/FoundationPage/FoundationBuildPageView",
	component: FoundationBuildPageView,
	decorators: [withDashboardProvider, withAuthProvider],
	args: {
		organizationName: organization,
		foundationName: name,
		foundation: MockFoundation,
		builds: [],
		error: undefined,
		version: { data: MockFoundationVersion, error: null },
		reviewedPlan: undefined,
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
		canApplyFoundation: true,
		isApplyDialogOpen: false,
		isApplying: false,
		applyError: undefined,
		onOpenApplyDialog: fn(),
		onCloseApplyDialog: fn(),
		onConfirmApply: fn(),
		now,
	},
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "14"),
				data: MockFoundationPlanBuild,
			},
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

export const BuildReadFailed: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		error: mockApiError({ message: "Unable to read the build." }),
		tab: "logs",
		logs: MockFoundationPlanLogs.slice(0, 4),
	},
};

const mockNoPermissions: FoundationPermissions = {
	canUpdateFoundation: false,
	canApplyFoundation: false,
	canDeleteFoundation: false,
	canAttachFoundation: false,
};

export const WithoutPermissions: Story = {
	args: {
		build: MockFoundationRunningPlanBuild,
		tab: "logs",
		logs: MockFoundationPlanLogs.slice(0, 4),
		canCancel: false,
		canPlanAgain: false,
		canApplyFoundation: false,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: mockNoPermissions },
			{
				key: foundationBuildKey(organization, name, "14"),
				data: MockFoundationPlanBuild,
			},
		],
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
				key: foundationBuildKey(organization, name, "14"),
				data: MockFoundationPlanBuild,
			},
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
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "17"),
				data: MockFoundationDestroyPlanBuild,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "17" },
			},
		},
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

const mockCancelingApply: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	job: { ...MockFoundationRunningApplyBuild.job, status: "canceling" },
};

export const CancelingApply: Story = {
	args: {
		build: mockCancelingApply,
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes"],
		tab: "logs",
		logs: MockFoundationApplyLogs.slice(0, 2),
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockCancelingApply,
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
	args: {
		build: mockCancelingApply,
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes"],
		tab: "logs",
		logs: MockFoundationApplyLogs.slice(0, 2),
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockCancelingApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Force cancel" }),
		);
	},
};

const mockSucceededApply: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	has_state: true,
	updated_at: "2026-12-16T11:59:08Z",
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "succeeded",
		completed_at: "2026-12-16T11:59:08Z",
	},
	outputs: MockFoundation.outputs,
};

export const SucceededApply: Story = {
	args: {
		build: mockSucceededApply,
		builds: [mockSucceededApply],
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes", "outputs"],
		tab: "logs",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

export const SucceededApplyChanges: Story = {
	args: {
		build: mockSucceededApply,
		builds: [mockSucceededApply],
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes", "outputs"],
		tab: "changes",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

export const SucceededApplyOutputs: Story = {
	args: {
		build: mockSucceededApply,
		builds: [mockSucceededApply],
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes", "outputs"],
		tab: "outputs",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

const mockFirstPlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	id: "test-foundation-build-11",
	build_number: 11,
	foundation_version_id: MockFoundationApplyBuild.foundation_version_id,
	foundation_version_name: MockFoundationApplyBuild.foundation_version_name,
};

const mockFoundationWithNewerApply: Foundation = {
	...MockFoundation,
	applied_build_id: mockSucceededApply.id,
};

export const OlderSucceededApply: Story = {
	args: {
		build: MockFoundationApplyBuild,
		builds: [
			mockSucceededApply,
			MockFoundationPlanBuild,
			MockFoundationApplyBuild,
		],
		foundation: mockFoundationWithNewerApply,
		reviewedPlan: { data: mockFirstPlan, error: null },
		tabs: ["logs", "changes", "outputs"],
		tab: "logs",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFoundationWithNewerApply,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "12"),
				data: MockFoundationApplyBuild,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "12" },
			},
		},
	},
};

const mockOutputsPlan: FoundationBuild = {
	...MockFoundationPlanBuild,
	plan_summary: {
		resource_changes: [
			{ address: "kubernetes_service.mirror", actions: ["create"] },
		],
		output_changes: [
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
};

export const ApplyChangingOutputs: Story = {
	args: {
		build: mockSucceededApply,
		builds: [mockSucceededApply],
		reviewedPlan: { data: mockOutputsPlan, error: null },
		tabs: ["logs", "changes", "outputs"],
		tab: "logs",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

const mockFailedApply: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	updated_at: "2026-12-16T11:59:40Z",
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "failed",
		error: "Terraform was killed.",
		error_code: "TERRAFORM_KILLED",
		completed_at: "2026-12-16T11:59:40Z",
	},
};

const mockFailedFoundation: Foundation = {
	...MockFoundation,
	status: "failed",
	state_may_be_incomplete: true,
};

export const FailedApply: Story = {
	args: {
		build: mockFailedApply,
		builds: [mockFailedApply],
		foundation: mockFailedFoundation,
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes"],
		tab: "logs",
		logs: MockFoundationApplyLogs.slice(0, 2),
	},
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockFailedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockFailedApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

const mockCanceledApply: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	last_heartbeat_at: undefined,
	updated_at: "2026-12-16T11:59:10Z",
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "canceled",
		worker_id: undefined,
		worker_name: undefined,
		started_at: undefined,
		completed_at: "2026-12-16T11:59:10Z",
	},
};

export const CanceledApplyThatNeverRan: Story = {
	args: {
		build: mockCanceledApply,
		builds: [mockCanceledApply],
		reviewedPlan: { data: MockFoundationPlanBuild, error: null },
		tabs: ["logs", "changes"],
		tab: "logs",
		logs: [],
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockCanceledApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

const mockSucceededDestroy: FoundationBuild = {
	...mockSucceededApply,
	id: "test-foundation-build-18",
	build_number: 18,
	action: "destroy",
	plan_build_id: MockFoundationDestroyPlanBuild.id,
	created_at: "2026-12-16T11:59:20Z",
	updated_at: "2026-12-16T11:59:26Z",
	last_heartbeat_at: "2026-12-16T11:59:26Z",
	job: {
		...mockSucceededApply.job,
		created_at: "2026-12-16T11:59:20Z",
		started_at: "2026-12-16T11:59:21Z",
		completed_at: "2026-12-16T11:59:26Z",
	},
	outputs: undefined,
};

const mockDestroyedFoundation: Foundation = {
	...MockFoundation,
	status: "destroyed",
	applied_build_id: undefined,
	outputs: undefined,
};

export const SucceededDestroy: Story = {
	args: {
		build: mockSucceededDestroy,
		builds: [mockSucceededDestroy],
		foundation: mockDestroyedFoundation,
		reviewedPlan: { data: MockFoundationDestroyPlanBuild, error: null },
		tabs: ["logs", "changes"],
		tab: "logs",
		logs: MockFoundationDestroyLogs,
	},
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: mockDestroyedFoundation,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "18"),
				data: mockSucceededDestroy,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "18" },
			},
		},
	},
};

export const ReviewedPlanLoading: Story = {
	args: {
		...SucceededApplyChanges.args,
		reviewedPlan: { data: undefined, error: null },
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

export const ReviewedPlanLoadError: Story = {
	args: {
		build: mockSucceededApply,
		builds: [mockSucceededApply],
		error: mockApiError({ message: "Unable to read the reviewed plan." }),
		reviewedPlan: {
			data: undefined,
			error: new Error("Unable to read the reviewed plan."),
		},
		tabs: ["logs", "changes", "outputs"],
		tab: "changes",
		logs: MockFoundationApplyLogs,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "15"),
				data: mockSucceededApply,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "15" },
			},
		},
	},
};

export const ApplyDialog: Story = {
	args: {
		build: MockFoundationPlanBuild,
		logs: MockFoundationPlanLogs,
		isApplyDialogOpen: true,
	},
};

export const ApplyDialogRefused: Story = {
	args: {
		build: MockFoundationPlanBuild,
		logs: MockFoundationPlanLogs,
		isApplyDialogOpen: true,
		applyError: mockApiError({
			message: "The plan is stale.",
			detail: "An apply or destroy finished after the plan ran.",
		}),
	},
};

export const ApplyDialogForStalePlan: Story = {
	args: {
		build: mockStalePlan,
		logs: MockFoundationPlanLogs,
		isApplyDialogOpen: true,
	},
};

export const DestroyDialog: Story = {
	args: {
		build: MockFoundationDestroyPlanBuild,
		logs: MockFoundationPlanLogs,
		isApplyDialogOpen: true,
	},
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationBuildKey(organization, name, "17"),
				data: MockFoundationDestroyPlanBuild,
			},
		],
		reactRouter: {
			location: {
				pathParams: { organization, foundation: name, buildNumber: "17" },
			},
		},
	},
};
