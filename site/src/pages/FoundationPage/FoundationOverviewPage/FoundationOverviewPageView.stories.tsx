import type { Meta, StoryObj } from "@storybook/react-vite";
import { foundationVersionKey } from "#/api/queries/foundations";
import type { Foundation, ProvisionerDaemon } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationImpact,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationProvisioner,
	MockFoundationVersion,
	mockApiError,
} from "#/testHelpers/entities";
import { withDashboardProvider } from "#/testHelpers/storybook";
import { FoundationOverviewPageView } from "./FoundationOverviewPageView";

const meta: Meta<typeof FoundationOverviewPageView> = {
	title: "pages/FoundationPage/FoundationOverviewPageView",
	component: FoundationOverviewPageView,
	decorators: [withDashboardProvider],
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionKey(
					MockFoundationNeverApplied.id,
					MockFoundationVersion.id,
				),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionKey(
					MockFoundationNeedsReconciliation.id,
					MockFoundationVersion.id,
				),
				data: MockFoundationVersion,
			},
		],
	},
	args: {
		foundation: MockFoundation,
		organizationName: MockDefaultOrganization.name,
		reconcileCommand: `coder exp foundations reconcile ${MockFoundation.name}`,
		impactTemplates: MockFoundationImpact.templates,
		impactError: undefined,
		provisionerDaemons: [MockFoundationProvisioner],
		provisionerDaemonsError: undefined,
	},
};

export default meta;
type Story = StoryObj<typeof FoundationOverviewPageView>;

export const Applied: Story = {};

export const NeverApplied: Story = {
	args: {
		foundation: MockFoundationNeverApplied,
		impactTemplates: [],
	},
};

export const NeedsReconciliation: Story = {
	args: {
		foundation: MockFoundationNeedsReconciliation,
		reconcileCommand: `coder exp foundations reconcile ${MockFoundationNeedsReconciliation.name}`,
	},
};

export const Failed: Story = {
	args: {
		foundation: { ...MockFoundation, status: "failed" },
	},
};

const mockFoundationWithChangedTemplates: Foundation = {
	...MockFoundation,
	templates: [
		...MockFoundation.templates,
		{
			id: "test-pending-template",
			name: "gpu-workspaces",
			display_name: "GPU Workspaces",
			icon: "/icon/docker.svg",
			associated: true,
			in_last_apply: false,
		},
		{
			id: "test-detached-template",
			name: "legacy-template",
			display_name: "",
			icon: "",
			associated: false,
			in_last_apply: true,
		},
	],
};

export const PendingAndDetachedTemplates: Story = {
	args: { foundation: mockFoundationWithChangedTemplates },
};

const mockSharedOutdatedProvisioner: ProvisionerDaemon = {
	...MockFoundationProvisioner,
	id: "test-shared-provisioner",
	name: "workspace-pool-0",
	job_types: [],
	api_version: "1.20",
};

export const ProvisionerWarnings: Story = {
	args: { provisionerDaemons: [mockSharedOutdatedProvisioner] },
};

export const NoMatchingProvisioner: Story = {
	args: { provisionerDaemons: [] },
};

export const ProvisionerDaemonsError: Story = {
	args: {
		provisionerDaemons: undefined,
		provisionerDaemonsError: mockApiError({
			message: "Internal error fetching provisioner daemons.",
		}),
	},
};

export const LoadingWorkspaceCounts: Story = {
	args: {
		foundation: mockFoundationWithChangedTemplates,
		impactTemplates: undefined,
	},
};

export const WorkspaceCountsError: Story = {
	args: {
		impactTemplates: undefined,
		impactError: mockApiError({
			message: "Internal error assessing foundation impact.",
		}),
	},
};

export const AppliedWithoutOutputs: Story = {
	args: {
		foundation: { ...MockFoundation, outputs: [] },
	},
};

export const Destroyed: Story = {
	args: {
		foundation: {
			...MockFoundationNeverApplied,
			status: "destroyed",
			templates: MockFoundation.templates,
		},
	},
};

export const NoTemplates: Story = {
	args: {
		foundation: { ...MockFoundation, templates: [] },
		impactTemplates: [],
	},
};

export const NonStringOutputs: Story = {
	args: {
		foundation: {
			...MockFoundation,
			outputs: [
				...MockFoundation.outputs,
				{
					name: "node_pools",
					type: ["map", ["object", { size: "number", zone: "string" }]],
					sensitive: false,
					value: { default: { size: 3, zone: "us-east1-b" } },
				},
				{ name: "replicas", type: "number", sensitive: false, value: 3 },
				{ name: "enabled", type: "bool", sensitive: false, value: true },
			],
		},
	},
};
