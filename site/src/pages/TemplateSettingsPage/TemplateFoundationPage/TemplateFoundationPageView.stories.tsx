import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { templateFoundationSwitchImpactKey } from "#/api/queries/foundations";
import { templateVersionsQueryKey } from "#/api/queries/templates";
import type {
	Foundation,
	ProvisionerDaemon,
	TemplateFoundationSwitchImpact,
} from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationEdge,
	MockFoundationNeverApplied,
	MockProvisioner,
	MockTemplate,
	MockTemplateFoundationSwitchImpact,
	MockTemplateVersion,
	MockTemplateVersion2,
	MockTemplateWithFoundation,
	mockApiError,
} from "#/testHelpers/entities";
import { withDashboardProvider } from "#/testHelpers/storybook";
import { TemplateFoundationPageView } from "./TemplateFoundationPageView";
import type { WorkspaceProvisioners } from "./WorkspaceProvisionerAlert";

const mockPendingFoundation: Foundation = {
	...MockFoundation,
	templates: MockFoundation.templates.map((template) => ({
		...template,
		in_last_apply: false,
	})),
};

/** A daemon that runs MockTemplate's workspace builds with foundation outputs. */
const mockWorkspaceDaemon: ProvisionerDaemon = {
	...MockProvisioner,
	api_version: "1.21",
};

const mockOutdatedWorkspaceDaemon: ProvisionerDaemon = {
	...MockProvisioner,
	api_version: "1.20",
};

const mockOutdatedWorkspaceProvisioners: WorkspaceProvisioners = {
	tags: MockTemplateVersion.job.tags,
	daemons: [mockOutdatedWorkspaceDaemon],
	error: null,
};

const mockSwitchImpact: TemplateFoundationSwitchImpact = {
	...MockTemplateFoundationSwitchImpact,
	foundation_id: MockFoundationEdge.id,
};

const meta: Meta<typeof TemplateFoundationPageView> = {
	title: "pages/TemplateSettingsPage/TemplateFoundationPageView",
	component: TemplateFoundationPageView,
	decorators: [withDashboardProvider],
	args: {
		template: MockTemplate,
		organizationName: MockTemplate.organization_name,
		foundations: [
			MockFoundation,
			MockFoundationEdge,
			MockFoundationNeverApplied,
		],
		foundationsError: null,
		canUseByFoundationId: {
			[MockFoundation.id]: true,
			[MockFoundationEdge.id]: true,
			[MockFoundationNeverApplied.id]: true,
		},
		canUseError: null,
		canUpdateTemplate: true,
		workspaceProvisioners: {
			tags: MockTemplateVersion.job.tags,
			daemons: [mockWorkspaceDaemon],
			error: null,
		},
	},
};

export default meta;
type Story = StoryObj<typeof TemplateFoundationPageView>;

/** Picks MockFoundationEdge and opens the switch dialog with its output diff. */
const openSwitchDialog: Story["play"] = async ({ canvasElement }) => {
	const canvas = within(canvasElement);
	await userEvent.click(canvas.getByRole("combobox", { name: "Foundation" }));
	await userEvent.click(
		await screen.findByRole("option", {
			name: MockFoundationEdge.display_name,
		}),
	);
	// The picker hides the rest of the page until it finishes closing.
	await userEvent.click(await canvas.findByRole("button", { name: "Switch…" }));
};

export const NoFoundation: Story = {};

export const NoFoundationsInOrganization: Story = {
	args: {
		foundations: [],
		canUseByFoundationId: undefined,
	},
};

export const Loading: Story = {
	args: {
		foundations: undefined,
		canUseByFoundationId: undefined,
	},
};

export const LoadingError: Story = {
	args: {
		foundations: undefined,
		foundationsError: mockApiError({ message: "Failed to fetch foundations." }),
	},
};

export const CheckingPermissions: Story = {
	args: {
		template: MockTemplateWithFoundation,
		canUseByFoundationId: undefined,
	},
};

export const PermissionCheckError: Story = {
	args: {
		template: MockTemplateWithFoundation,
		canUseByFoundationId: undefined,
		canUseError: mockApiError({ message: "Failed to check permissions." }),
	},
};

export const RefetchError: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundationsError: mockApiError({ message: "Failed to fetch foundations." }),
	},
};

export const Attached: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
};

export const AttachedWithoutCompatibleProvisioner: Story = {
	args: {
		template: MockTemplateWithFoundation,
		workspaceProvisioners: mockOutdatedWorkspaceProvisioners,
	},
};

export const AttachedProvisionerCheckError: Story = {
	args: {
		template: MockTemplateWithFoundation,
		workspaceProvisioners: {
			tags: MockTemplateVersion.job.tags,
			daemons: undefined,
			error: mockApiError({ message: "Failed to fetch provisioner daemons." }),
		},
	},
};

export const AttachWithoutCompatibleProvisioner: Story = {
	args: {
		workspaceProvisioners: mockOutdatedWorkspaceProvisioners,
	},
	// Selects a foundation, which shows the warning before attaching.
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", { name: "Foundation" }),
		);
		await userEvent.click(
			await screen.findByRole("option", { name: MockFoundation.display_name }),
		);
	},
};

export const AttachedPendingApply: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundations: [
			mockPendingFoundation,
			MockFoundationEdge,
			MockFoundationNeverApplied,
		],
	},
};

export const AttachedToOnlyFoundation: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundations: [MockFoundation],
	},
};

export const AttachedToUnreadableFoundation: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundations: [MockFoundationEdge],
	},
};

export const CannotUseCurrentFoundation: Story = {
	args: {
		template: MockTemplateWithFoundation,
		canUseByFoundationId: {
			[MockFoundation.id]: false,
			[MockFoundationEdge.id]: true,
			[MockFoundationNeverApplied.id]: true,
		},
	},
};

export const CannotUseTargetFoundation: Story = {
	args: {
		canUseByFoundationId: {
			[MockFoundation.id]: true,
			[MockFoundationEdge.id]: false,
			[MockFoundationNeverApplied.id]: true,
		},
	},
	// Opens the picker to show the foundation the user may not use.
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", { name: "Foundation" }),
		);
	},
};

export const CannotUpdateTemplate: Story = {
	args: {
		template: MockTemplateWithFoundation,
		canUpdateTemplate: false,
	},
};

export const SwitchDialog: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
	parameters: {
		queries: [
			{
				key: templateFoundationSwitchImpactKey(
					MockTemplateWithFoundation.id,
					MockFoundationEdge.id,
				),
				data: mockSwitchImpact,
			},
			{
				key: templateVersionsQueryKey(MockTemplateWithFoundation.id),
				data: [MockTemplateVersion, MockTemplateVersion2],
			},
		],
	},
	play: openSwitchDialog,
};

export const SwitchDialogWithoutOutputChanges: Story = {
	args: {
		template: { ...MockTemplateWithFoundation, require_active_version: true },
		foundations: [
			MockFoundation,
			{ ...MockFoundationEdge, outputs: MockFoundation.outputs },
		],
	},
	parameters: {
		queries: [
			{
				key: templateFoundationSwitchImpactKey(
					MockTemplateWithFoundation.id,
					MockFoundationEdge.id,
				),
				data: { ...mockSwitchImpact, breaking_outputs: [], references: [] },
			},
		],
	},
	play: openSwitchDialog,
};

export const SwitchDialogFromUnreadableFoundation: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundations: [MockFoundationEdge],
	},
	parameters: {
		queries: [
			{
				key: templateFoundationSwitchImpactKey(
					MockTemplateWithFoundation.id,
					MockFoundationEdge.id,
				),
				data: mockSwitchImpact,
			},
			{
				key: templateVersionsQueryKey(MockTemplateWithFoundation.id),
				data: [MockTemplateVersion, MockTemplateVersion2],
			},
		],
	},
	play: openSwitchDialog,
};

export const SwitchDialogWithoutCompatibleProvisioner: Story = {
	args: {
		template: MockTemplateWithFoundation,
		workspaceProvisioners: mockOutdatedWorkspaceProvisioners,
	},
	parameters: {
		queries: [
			{
				key: templateFoundationSwitchImpactKey(
					MockTemplateWithFoundation.id,
					MockFoundationEdge.id,
				),
				data: mockSwitchImpact,
			},
			{
				key: templateVersionsQueryKey(MockTemplateWithFoundation.id),
				data: [MockTemplateVersion, MockTemplateVersion2],
			},
		],
	},
	play: openSwitchDialog,
};

export const SwitchDialogScanning: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getTemplateFoundationSwitchImpact",
		).mockReturnValue(new Promise(() => {}));
	},
	play: openSwitchDialog,
};

export const SwitchDialogScanError: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getTemplateFoundationSwitchImpact",
		).mockRejectedValue(
			mockApiError({ message: "Internal error assessing the switch." }),
		);
	},
	play: openSwitchDialog,
};

export const SwitchDialogVersionNamesError: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
	parameters: {
		queries: [
			{
				key: templateFoundationSwitchImpactKey(
					MockTemplateWithFoundation.id,
					MockFoundationEdge.id,
				),
				data: mockSwitchImpact,
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "getTemplateVersions").mockRejectedValue(
			mockApiError({ message: "Failed to fetch template versions." }),
		);
	},
	play: openSwitchDialog,
};

export const DetachDialog: Story = {
	args: {
		template: MockTemplateWithFoundation,
	},
	// Opens the detach confirmation.
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Detach…" }),
		);
	},
};
