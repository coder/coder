import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { foundationKey } from "#/api/queries/foundations";
import { MockOrganization, MockUserOwner } from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationPermissions,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import FoundationLayout from "./FoundationLayout";

const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationLayout",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: { pathParams: { organization, foundation: name } },
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				<div />,
			),
		}),
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

export const HeaderMenu: Story = {
	parameters: {
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Open menu" }),
		);
	},
};
