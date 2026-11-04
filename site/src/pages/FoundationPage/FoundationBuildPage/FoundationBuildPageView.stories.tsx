import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { foundationVersionKey } from "#/api/queries/foundations";
import type { FoundationBuild } from "#/api/typesGenerated";
import { linkToFoundation } from "#/modules/navigation";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationBuild,
	MockFoundationBuildLogs,
	MockFoundationFailedBuild,
	MockFoundationNeedsReconciliation,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationVersion,
} from "#/testHelpers/entities";
import { FoundationBuildPageView } from "./FoundationBuildPageView";

const meta: Meta<typeof FoundationBuildPageView> = {
	title: "pages/FoundationPage/FoundationBuildPageView",
	component: FoundationBuildPageView,
	parameters: {
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
		],
	},
	args: {
		foundation: MockFoundationApplying,
		build: MockFoundationRunningApplyBuild,
		logs: MockFoundationBuildLogs,
		logStreamFailed: false,
		reconcileCommand: `coder exp foundations reconcile ${MockFoundation.name}`,
		buildsPath: `${linkToFoundation(MockDefaultOrganization.name, MockFoundation.name)}/builds`,
		canCancel: true,
		isCanceling: false,
		onCancel: () => {},
		canDownloadState: true,
		isDownloadingState: false,
		onDownloadState: () => {},
		canApplyPlan: false,
		onApplyPlan: () => {},
	},
};

export default meta;
type Story = StoryObj<typeof FoundationBuildPageView>;

export const RunningWithLogs: Story = {};

export const PendingWithoutLogs: Story = {
	args: {
		build: {
			...MockFoundationRunningApplyBuild,
			job: { ...MockFoundationRunningApplyBuild.job, status: "pending" },
		},
		logs: [],
	},
};

export const SucceededPlan: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationPlanBuild,
		canApplyPlan: true,
	},
};

const mockFailedApplyWithCheckpoint: FoundationBuild = {
	...MockFoundationFailedBuild,
	job: {
		...MockFoundationFailedBuild.job,
		error:
			'Error: creating Secret "cache-credentials": secrets is forbidden: User "foundation-provisioner" cannot create resource "secrets"',
	},
	state_disposition: "checkpoint",
};

export const FailedApplyWithCheckpoint: Story = {
	args: {
		foundation: { ...MockFoundation, status: "failed" },
		build: mockFailedApplyWithCheckpoint,
	},
};

export const FailedApplyBeforeApplying: Story = {
	args: {
		foundation: { ...MockFoundation, status: "failed" },
		build: MockFoundationFailedBuild,
	},
};

const mockInterruptedApply: FoundationBuild = {
	...MockFoundationRunningApplyBuild,
	job: {
		...MockFoundationRunningApplyBuild.job,
		status: "failed",
		error: "The provisioner daemon disconnected before the build finished.",
		completed_at: "2026-10-02T12:10:00Z",
	},
	state_disposition: "unknown",
};

export const NeedsReconciliation: Story = {
	parameters: {
		queries: [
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
		foundation: MockFoundationNeedsReconciliation,
		build: mockInterruptedApply,
		reconcileCommand: `coder exp foundations reconcile ${MockFoundationNeedsReconciliation.name}`,
	},
};

export const Canceling: Story = {
	args: {
		build: {
			...MockFoundationRunningApplyBuild,
			job: { ...MockFoundationRunningApplyBuild.job, status: "canceling" },
		},
	},
};

export const InterruptedAndReconciled: Story = {
	args: {
		foundation: MockFoundation,
		build: mockInterruptedApply,
	},
};

export const SucceededApply: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationBuild,
	},
};

export const DownloadStateWarning: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationBuild,
	},
	// Opens the warning so the screenshot shows it.
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Download state…" }),
		);
	},
};

export const FinishedWithoutLogs: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationBuild,
		logs: [],
	},
};

export const LoadingLogs: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationBuild,
		logs: undefined,
	},
};

export const LogStreamFailed: Story = {
	args: {
		logStreamFailed: true,
	},
};

export const ApplyPlanBlocked: Story = {
	args: {
		build: MockFoundationPlanBuild,
		canApplyPlan: true,
	},
	// Hovers the button so the screenshot shows why it is unavailable.
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", { name: "Apply this Plan…" }),
		);
	},
};

export const DownloadingState: Story = {
	args: {
		foundation: MockFoundation,
		build: MockFoundationBuild,
		isDownloadingState: true,
	},
};
