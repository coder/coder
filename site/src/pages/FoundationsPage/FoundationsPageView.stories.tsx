import type { Meta, StoryObj } from "@storybook/react-vite";
import type { Foundation } from "#/api/typesGenerated";
import {
	MockOrganization,
	MockOrganization2,
	mockApiError,
} from "#/testHelpers/entities";
import {
	MockFoundation,
	MockNetworkFoundation,
} from "#/testHelpers/foundations";
import { FoundationsPageView } from "./FoundationsPageView";

const mockSandboxFoundation: Foundation = {
	...MockFoundation,
	id: "test-foundation-sandbox",
	name: "sandbox",
	display_name: "Sandbox",
	status: "never_applied",
	updated_at: "2026-12-15T12:00:00Z",
};
const mockClusterFoundation: Foundation = {
	...MockFoundation,
	id: "test-foundation-cluster",
	organization_id: MockOrganization2.id,
	name: "cluster",
	display_name: "Cluster",
	icon: "/icon/k8s.png",
	status: "destroyed",
	updated_at: "2026-12-10T12:00:00Z",
};

const meta: Meta<typeof FoundationsPageView> = {
	title: "pages/FoundationsPage",
	component: FoundationsPageView,
	args: {
		rows: [
			{ organization: MockOrganization, foundation: MockNetworkFoundation },
			{ organization: MockOrganization, foundation: mockSandboxFoundation },
			{ organization: MockOrganization, foundation: MockFoundation },
		],
		errors: [],
		isLoading: false,
		showOrganizations: false,
		canCreateFoundation: true,
		now: new Date("2026-12-16T12:00:00Z"),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationsPageView>;

export const OneOrganization: Story = {};

export const SeveralOrganizations: Story = {
	args: {
		rows: [
			{ organization: MockOrganization, foundation: MockNetworkFoundation },
			{ organization: MockOrganization, foundation: MockFoundation },
			{ organization: MockOrganization2, foundation: mockClusterFoundation },
		],
		showOrganizations: true,
	},
};

export const Empty: Story = {
	args: { rows: [] },
};

export const WithoutCreatePermission: Story = {
	args: { canCreateFoundation: false },
};

export const Loading: Story = {
	args: { rows: [], isLoading: true },
};

export const OrganizationLoadError: Story = {
	args: {
		rows: [
			{ organization: MockOrganization, foundation: MockNetworkFoundation },
			{ organization: MockOrganization, foundation: MockFoundation },
		],
		errors: [
			{
				organization: MockOrganization2,
				error: mockApiError({
					message: "An internal error occurred.",
					detail: "The database is not reachable.",
				}),
			},
		],
		showOrganizations: true,
	},
};

export const EveryOrganizationFails: Story = {
	args: {
		rows: [],
		errors: [
			{
				organization: MockOrganization,
				error: mockApiError({
					message: "An internal error occurred.",
				}),
			},
			{
				organization: MockOrganization2,
				error: mockApiError({
					message: "An internal error occurred.",
				}),
			},
		],
		showOrganizations: true,
	},
};

export const SomeOrganizationsLoading: Story = {
	args: {
		rows: [
			{ organization: MockOrganization, foundation: MockNetworkFoundation },
			{ organization: MockOrganization, foundation: MockFoundation },
		],
		isLoading: true,
		showOrganizations: true,
	},
};
