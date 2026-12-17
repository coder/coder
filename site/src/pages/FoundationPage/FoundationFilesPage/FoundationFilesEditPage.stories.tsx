import type { Meta, StoryObj } from "@storybook/react-vite";
import { type QueryClient, useQueryClient } from "react-query";
import { screen, spyOn, userEvent } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	foundationKey,
	foundationVersionKey,
	foundationVersionsKey,
} from "#/api/queries/foundations";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import { MockOrganization, MockUserOwner } from "#/testHelpers/entities";
import {
	foundationPermissionsKey,
	MockFoundation,
	MockFoundationFiles,
	MockFoundationFirstVersion,
	MockFoundationPermissions,
	MockFoundationVersion,
	MockFoundationWithoutVersion,
	MockNeverAppliedFoundation,
} from "#/testHelpers/foundations";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { TarWriter } from "#/utils/tar";
import FoundationFilesEditPage from "./FoundationFilesEditPage";

const organization = MockOrganization.name;
const name = MockFoundation.name;

const meta: Meta<typeof FoundationLayout> = {
	title: "pages/FoundationPage/FoundationFilesEditPage",
	component: FoundationLayout,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		experiments: ["foundations"],
		reactRouter: reactRouterParameters({
			location: {
				path: "/foundations/:organization/:foundation/files/edit",
				pathParams: { organization, foundation: name },
			},
			routing: reactRouterOutlet(
				{ path: "/foundations/:organization/:foundation" },
				{ path: "files/edit", element: <FoundationFilesEditPage /> },
			),
		}),
	},
	beforeEach: async () => {
		const archive = new TarWriter();
		for (const [path, content] of Object.entries(MockFoundationFiles)) {
			archive.addFile(path, content);
		}
		await archive.write();
		spyOn(API, "getFile").mockResolvedValue(archive.buffer);
	},
};

export default meta;
type Story = StoryObj<typeof FoundationLayout>;

// Story parameters merge deeply, so the search is added only where a version
// is edited.
const versionRoute = reactRouterParameters({
	location: { searchParams: { version: MockFoundationVersion.name } },
});

const mockVersions = {
	pages: [[MockFoundationVersion, MockFoundationFirstVersion]],
	pageParams: [0],
};

export const Edit: Story = {
	parameters: {
		reactRouter: versionRoute,
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(
					organization,
					name,
					MockFoundationVersion.name,
				),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersions,
			},
		],
	},
};

export const Edited: Story = {
	parameters: {
		reactRouter: versionRoute,
		queries: [
			{ key: foundationKey(organization, name), data: MockFoundation },
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
			{
				key: foundationVersionKey(
					organization,
					name,
					MockFoundationVersion.name,
				),
				data: MockFoundationVersion,
			},
			{
				key: foundationVersionsKey(organization, name),
				data: mockVersions,
			},
		],
	},
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Create file" }),
		);
		await user.type(screen.getByLabelText("File path"), "versions.tf");
		await user.click(screen.getByRole("button", { name: "Create" }));
	},
};

export const FirstVersion: Story = {
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockFoundationWithoutVersion,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
};

let capturedQueryClient: QueryClient | undefined;

export const NewVersionPushed: Story = {
	decorators: [
		(Story) => {
			capturedQueryClient = useQueryClient();
			return <Story />;
		},
	],
	parameters: {
		queries: [
			{
				key: foundationKey(organization, name),
				data: MockFoundationWithoutVersion,
			},
			{ key: foundationPermissionsKey, data: MockFoundationPermissions },
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getFoundation").mockResolvedValue(
			MockNeverAppliedFoundation,
		);
	},
	play: async () => {
		if (!capturedQueryClient) {
			throw new Error("query client was not captured by the story decorator");
		}
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("button", { name: "Create file" }),
		);
		await user.type(screen.getByLabelText("File path"), "versions.tf");
		await user.click(screen.getByRole("button", { name: "Create" }));
		await capturedQueryClient.refetchQueries({
			queryKey: foundationKey(organization, name),
			exact: true,
		});
		await screen.findByText(
			"A new version was pushed after this editor opened.",
		);
	},
};
