import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, userEvent, within } from "storybook/test";
import { templates } from "#/api/queries/templates";
import { usersKey } from "#/api/queries/users";
import type { User } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import {
	MockNoPermissions,
	MockPermissions,
	MockTemplate,
	MockUserMember,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { setupMatchMedia } from "#/testHelpers/matchMedia";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { WorkspacesFilter } from "./WorkspacesFilter";

// Stateful harness so `filter.update` feeds back into the combobox value the way
// the real `useFilter` hook does, letting interactions assert the emitted query.
const WorkspacesFilterHarness = ({
	initialQuery = "",
	error,
}: {
	initialQuery?: string;
	error?: unknown;
}) => {
	const [query, setQuery] = useState(initialQuery);
	const filter: UseFilterResult = {
		query,
		values: {},
		used: query.length > 0,
		update: (next) => setQuery(typeof next === "string" ? next : ""),
		debounceUpdate: (next) => setQuery(typeof next === "string" ? next : ""),
		cancelDebounce: () => {},
	};

	return (
		<div className="flex flex-col gap-2">
			<WorkspacesFilter filter={filter} error={error} />
			<output data-testid="filter-query">{query}</output>
		</div>
	);
};

const meta: Meta<typeof WorkspacesFilterHarness> = {
	title: "pages/WorkspacesPage/WorkspacesFilter",
	component: WorkspacesFilterHarness,
	parameters: {
		user: MockUserOwner,
		permissions: MockPermissions,
	},
	decorators: [withAuthProvider, withDashboardProvider],
};

export default meta;
type Story = StoryObj<typeof WorkspacesFilterHarness>;

const PLACEHOLDER = "Search and filter workspaces…";

export const Default: Story = {
	args: { initialQuery: "owner:me" },
};

export const SelectStatusOption: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);

		await userEvent.click(canvas.getByRole("button", { name: "Filters" }));
		await userEvent.click(
			await body.findByRole("option", { name: /running/i }),
		);
	},
};

export const OrdinaryUserGetsOwnerChip: Story = {
	args: { initialQuery: "owner:me" },
	parameters: { permissions: MockNoPermissions },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
	},
};

export const WithFilterError: Story = {
	args: {
		initialQuery: "owner:me",
		error: mockApiError({
			message: "Invalid filter query.",
			validations: [
				{ field: "q", detail: 'Query param "q" has an invalid value.' },
			],
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const input = canvas.getByRole("combobox", { name: PLACEHOLDER });
		await expect(input).toHaveAttribute("aria-invalid", "true");
		const alert = await canvas.findByRole("alert");
		await expect(input).toHaveAttribute("aria-errormessage", alert.id);
	},
};

export const OrdinaryUserSeesOwner: Story = {
	args: { initialQuery: "" },
	parameters: {
		permissions: MockNoPermissions,
		queries: [{ key: templates().queryKey, data: [MockTemplate] }],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
	},
};

const mockOwnerMenuUsers = [
	"alice",
	"bob",
	"carmen",
	"devon",
	"elena",
	"farid",
	"grace",
	"hiro",
	"ines",
	"jamal",
	"kofi",
	"lena",
].map((username, index) => ({
	...MockUserMember,
	id: `owner-menu-user-${index}`,
	username,
}));

const ownerMenuUsersQuery = (query: string, matches: readonly User[]) => ({
	key: usersKey({ q: `${query} include_system:true`, limit: 25 }),
	data: { users: matches, count: matches.length },
});

const openOwnerMenu = async (canvasElement: HTMLElement) => {
	const body = within(canvasElement.ownerDocument.body);
	await userEvent.click(
		within(canvasElement).getByRole("button", { name: "Filters" }),
	);
	await userEvent.hover(await body.findByRole("option", { name: "Owner" }));
	await body.findByRole("button", { name: "Shared with you" });
};

export const OwnerMenuSharedWithYou: Story = {
	args: { initialQuery: "shared_with_user:me" },
	parameters: {
		queries: [ownerMenuUsersQuery("", mockOwnerMenuUsers)],
	},
	play: async ({ canvasElement }) => {
		await openOwnerMenu(canvasElement);
		await within(canvasElement.ownerDocument.body).findByRole("button", {
			name: "alice",
		});
	},
};

export const OwnerMenuSearchWithoutMatches: Story = {
	args: { initialQuery: "owner:me" },
	parameters: {
		queries: [
			ownerMenuUsersQuery("", mockOwnerMenuUsers),
			ownerMenuUsersQuery("nobody", []),
		],
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		await openOwnerMenu(canvasElement);
		await userEvent.type(
			await body.findByRole("textbox", { name: "Search Owner" }),
			"nobody",
		);
		await body.findByText("No matching options");
	},
};

export const MobileOwnerMenu: Story = {
	args: { initialQuery: "owner:me" },
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		pixel: { matrix: { viewports: ["phone"] } },
		queries: [ownerMenuUsersQuery("", mockOwnerMenuUsers)],
	},
	beforeEach: () =>
		setupMatchMedia({
			[mobileViewportMediaQuery]: true,
		}).restore,
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		await userEvent.click(
			within(canvasElement).getByRole("combobox", { name: PLACEHOLDER }),
		);
		await userEvent.click(await body.findByRole("option", { name: "Owner" }));
		await body.findByRole("option", { name: "alice" });
	},
};

export const OrdinaryUserOwnerMenu: Story = {
	args: { initialQuery: "shared_with_user:me" },
	parameters: { permissions: MockNoPermissions },
	play: async ({ canvasElement }) => {
		await openOwnerMenu(canvasElement);
	},
};
