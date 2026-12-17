import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn } from "storybook/test";
import {
	reactRouterNestedAncestors,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationKey,
	latestFoundationBuildsKey,
} from "#/api/queries/foundations";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import {
	MockOrganization,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationPermissions,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationBuildPage from "./FoundationBuildPage";

const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationBuildPage> = {
	title: "pages/FoundationPage/FoundationBuildPage",
	component: FoundationBuildPage,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: latestFoundationBuildsKey(organization, name), data: [] },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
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
type Story = StoryObj<typeof FoundationBuildPage>;

export const Loading: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getFoundationBuild").mockRejectedValue(
			mockApiError({ message: "Build 14 not found." }),
		);
	},
};
