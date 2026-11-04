import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, userEvent, within } from "storybook/test";
import type { Foundation } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationEdge,
	MockFoundationNeverApplied,
	MockTemplate,
	MockTemplateWithFoundation,
	mockApiError,
} from "#/testHelpers/entities";
import { withDashboardProvider } from "#/testHelpers/storybook";
import { TemplateFoundationPageView } from "./TemplateFoundationPageView";

const mockPendingFoundation: Foundation = {
	...MockFoundation,
	templates: MockFoundation.templates.map((template) => ({
		...template,
		in_last_apply: false,
	})),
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
	play: openSwitchDialog,
};

export const SwitchDialogFromUnreadableFoundation: Story = {
	args: {
		template: MockTemplateWithFoundation,
		foundations: [MockFoundationEdge],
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
