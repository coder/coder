import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { mockApiError } from "#/testHelpers/entities";
import {
	MockFoundation,
	MockFoundationPermissions,
	MockNetworkFoundation,
} from "#/testHelpers/foundations";
import { TemplateFoundationPageView } from "./TemplateFoundationPageView";

const meta: Meta<typeof TemplateFoundationPageView> = {
	title: "pages/TemplateSettingsPage/TemplateFoundationPageView",
	component: TemplateFoundationPageView,
	args: {
		currentFoundationId: MockFoundation.id,
		currentFoundation: MockFoundation,
		currentFoundationError: null,
		isLoadingCurrentFoundation: false,
		chosenFoundationId: MockFoundation.id,
		chosenFoundation: MockFoundation,
		chosenFoundationError: null,
		isLoadingChosenFoundation: false,
		foundations: [MockFoundation, MockNetworkFoundation],
		foundationPermissions: MockFoundationPermissions,
		error: null,
		isSaving: false,
		isDetaching: false,
		pendingChange: undefined,
		onChooseFoundation: fn(),
		onSave: fn(),
		onDetach: fn(),
		onConfirmChange: fn(),
		onCancelChange: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof TemplateFoundationPageView>;

export const LoadErrorWithFoundations: Story = {
	args: {
		error: mockApiError({ message: "Unable to list the foundations." }),
	},
};

export const LoadingCurrentFoundation: Story = {
	args: {
		currentFoundation: undefined,
		isLoadingCurrentFoundation: true,
		chosenFoundation: undefined,
		isLoadingChosenFoundation: true,
	},
};

export const ChosenFoundationLoadError: Story = {
	args: {
		chosenFoundationId: MockNetworkFoundation.id,
		chosenFoundation: undefined,
		chosenFoundationError: mockApiError({
			message: "Unable to read the foundation.",
		}),
	},
};

export const Saving: Story = {
	args: {
		chosenFoundationId: MockNetworkFoundation.id,
		chosenFoundation: MockNetworkFoundation,
		isSaving: true,
	},
};

export const Detaching: Story = {
	args: {
		isDetaching: true,
	},
};
