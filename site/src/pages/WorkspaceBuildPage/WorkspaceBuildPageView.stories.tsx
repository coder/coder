import type { Meta, StoryObj } from "@storybook/react-vite";
import { linkToFoundation } from "#/modules/navigation";
import {
	MockDefaultOrganization,
	MockFailedWorkspaceBuild,
	MockFoundation,
	MockWorkspaceBuild,
	MockWorkspaceBuildFoundation,
	MockWorkspaceBuildLogs,
} from "#/testHelpers/entities";
import { WorkspaceBuildPageView } from "./WorkspaceBuildPageView";

const defaultBuilds = Array.from({ length: 15 }, (_, i) => ({
	...MockWorkspaceBuild,
	id: `${i}`,
	build_number: i,
}));

const meta: Meta<typeof WorkspaceBuildPageView> = {
	title: "pages/WorkspaceBuildPage",
	component: WorkspaceBuildPageView,
	args: {
		build: MockWorkspaceBuild,
		logs: MockWorkspaceBuildLogs,
		builds: defaultBuilds,
		activeBuildNumber: defaultBuilds[0].build_number,
	},
};

export default meta;
type Story = StoryObj<typeof WorkspaceBuildPageView>;

export const Loaded: Story = {};

export const LoadingBuildLogs: Story = {
	args: {
		builds: undefined,
	},
};

const failedBuild = {
	...MockFailedWorkspaceBuild("delete"),
	build_number: 123123123123,
};

export const FailedDelete: Story = {
	args: {
		build: failedBuild,
		builds: [failedBuild, ...defaultBuilds],
		activeBuildNumber: failedBuild.build_number,
	},
};

const mockBuildWithFoundation = {
	...MockWorkspaceBuild,
	foundation: MockWorkspaceBuildFoundation,
};

export const WithFoundation: Story = {
	args: {
		build: mockBuildWithFoundation,
		showFoundation: true,
		foundationLink: linkToFoundation(
			MockDefaultOrganization.name,
			MockFoundation.name,
		),
	},
};

export const WithUnreadableFoundation: Story = {
	args: {
		build: mockBuildWithFoundation,
		showFoundation: true,
	},
};

export const DeletedWorkspace: Story = {
	args: {
		build: undefined,
		buildError: new Error("Request failed with status code 404"),
		deletedWorkspaceBanner: {
			createWorkspaceLink: "/templates/test-template/workspace",
			templateName: "Test Template",
		},
		builds: undefined,
		activeBuildNumber: 1,
	},
};
