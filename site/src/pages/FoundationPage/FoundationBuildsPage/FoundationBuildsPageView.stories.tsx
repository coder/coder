import type { Meta, StoryObj } from "@storybook/react-vite";
import { foundationVersionKey } from "#/api/queries/foundations";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationApplying,
	MockFoundationBuild,
	MockFoundationFailedBuild,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
	MockFoundationVersion,
	mockApiError,
} from "#/testHelpers/entities";
import { FoundationBuildsPageView } from "./FoundationBuildsPageView";

const meta: Meta<typeof FoundationBuildsPageView> = {
	title: "pages/FoundationPage/FoundationBuildsPageView",
	component: FoundationBuildsPageView,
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
		organizationName: MockDefaultOrganization.name,
		builds: [
			MockFoundationRunningApplyBuild,
			MockFoundationPlanBuild,
			MockFoundationFailedBuild,
			MockFoundationBuild,
		],
		error: undefined,
	},
};

export default meta;
type Story = StoryObj<typeof FoundationBuildsPageView>;

export const Builds: Story = {};

export const Interrupted: Story = {
	args: {
		builds: [
			{
				...MockFoundationRunningApplyBuild,
				job: {
					...MockFoundationRunningApplyBuild.job,
					status: "failed",
					error: "The provisioner daemon disconnected.",
				},
				state_disposition: "unknown",
			},
			MockFoundationBuild,
		],
	},
};

export const Loading: Story = {
	args: { builds: undefined },
};

export const Empty: Story = {
	args: { builds: [] },
};

export const LoadError: Story = {
	args: {
		builds: undefined,
		error: mockApiError({
			message: "Internal error fetching foundation builds.",
		}),
	},
};

export const RefetchError: Story = {
	args: {
		error: mockApiError({
			message: "Internal error fetching foundation builds.",
		}),
	},
};
