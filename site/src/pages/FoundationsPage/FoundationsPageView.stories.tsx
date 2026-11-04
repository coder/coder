import type { Meta, StoryObj } from "@storybook/react-vite";
import { foundationVersionKey } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationNeedsReconciliation,
	MockFoundationNeverApplied,
	MockFoundationVersion,
	MockOrganization2,
	mockApiError,
} from "#/testHelpers/entities";
import { pixelWithTablet } from "#/testHelpers/pixel";
import { FoundationsPageView } from "./FoundationsPageView";

const mockFailedFoundation: Foundation = {
	...MockFoundation,
	id: "test-foundation-failed",
	name: "edge-proxies",
	display_name: "",
	description: "",
	icon: "",
	status: "failed",
	outputs: [],
	templates: [],
};

const meta: Meta<typeof FoundationsPageView> = {
	title: "pages/FoundationsPage",
	component: FoundationsPageView,
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{
				key: foundationVersionKey(MockFoundation.id, MockFoundationVersion.id),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionKey(
					MockFoundationNeedsReconciliation.id,
					MockFoundationVersion.id,
				),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionKey(
					mockFailedFoundation.id,
					MockFoundationVersion.id,
				),
				data: MockFoundationVersion,
			},
		],
	},
	args: {
		error: undefined,
		showOrganizations: false,
		canCreateFoundations: true,
	},
};

export default meta;
type Story = StoryObj<typeof FoundationsPageView>;

const mockDestroyedFoundation: Foundation = {
	...MockFoundationNeverApplied,
	id: "test-foundation-destroyed",
	name: "old-cluster",
	display_name: "Old Cluster",
	status: "destroyed",
};

export const WithFoundations: Story = {
	args: {
		foundations: [
			MockFoundation,
			MockFoundationNeedsReconciliation,
			mockFailedFoundation,
			MockFoundationNeverApplied,
			mockDestroyedFoundation,
		].map((foundation) => ({
			foundation,
			organization: MockDefaultOrganization,
		})),
	},
};

export const WithOrganizations: Story = {
	args: {
		showOrganizations: true,
		foundations: [
			{ foundation: MockFoundation, organization: MockDefaultOrganization },
			{
				foundation: MockFoundationNeverApplied,
				organization: MockOrganization2,
			},
		],
	},
};

export const CannotCreate: Story = {
	args: {
		canCreateFoundations: false,
		foundations: [
			{ foundation: MockFoundation, organization: MockDefaultOrganization },
		],
	},
};

export const Empty: Story = {
	args: { foundations: [] },
};

export const EmptyCannotCreate: Story = {
	args: { foundations: [], canCreateFoundations: false },
};

export const Loading: Story = {
	args: { foundations: undefined },
};

export const RefetchError: Story = {
	args: {
		foundations: [
			{ foundation: MockFoundation, organization: MockDefaultOrganization },
		],
		error: mockApiError({
			message: "Internal error fetching foundations.",
			detail: "The database is unavailable.",
		}),
	},
};

export const ErrorState: Story = {
	args: {
		foundations: undefined,
		error: mockApiError({
			message: "Internal error fetching foundations.",
			detail: "The database is unavailable.",
		}),
	},
};
