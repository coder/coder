import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";
import type { SharedWorkspaceActor } from "#/api/typesGenerated";
import { generateUUID } from "#/utils/random";
import { WorkspaceSharingIndicator } from "./WorkspaceSharingIndicator";

const mockUser = (
	name: string,
	roles: SharedWorkspaceActor["roles"] = ["use"],
): SharedWorkspaceActor => ({
	id: generateUUID(),
	actor_type: "user",
	name,
	roles,
});

const mockGroup = (
	name: string,
	roles: SharedWorkspaceActor["roles"] = ["use"],
): SharedWorkspaceActor => ({
	id: generateUUID(),
	actor_type: "group",
	name,
	roles,
});

const hoverTrigger = async (canvasElement: HTMLElement) => {
	const trigger = canvasElement.querySelector("svg");
	if (!trigger) {
		throw new Error("Could not find trigger element");
	}
	await userEvent.hover(trigger);
};

const meta: Meta<typeof WorkspaceSharingIndicator> = {
	title: "pages/WorkspacesPage/WorkspaceSharingIndicator",
	component: WorkspaceSharingIndicator,
	args: {
		settingsPath: "/@owner/my-workspace/settings/sharing",
	},
	decorators: [
		(Story) => (
			<div className="p-8">
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof WorkspaceSharingIndicator>;

export const SingleUser: Story = {
	args: {
		sharedWith: [mockUser("alice")],
	},
	play: async ({ canvasElement, step }) => {
		await step("activate hover trigger", async () => {
			await hoverTrigger(canvasElement);
			await waitFor(() =>
				expect(screen.getByRole("dialog")).toHaveTextContent("alice"),
			);
		});
	},
};

export const WithoutChangePermissionsLink: Story = {
	args: {
		sharedWith: [mockUser("alice")],
		settingsPath: undefined,
	},
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", {
				name: "Workspace permissions",
			}),
		);
		await screen.findByRole("dialog");
	},
};

export const SingleAdmin: Story = {
	args: {
		sharedWith: [mockUser("alice", ["admin"])],
	},
	play: async ({ canvasElement, step }) => {
		await step("activate hover trigger", async () => {
			await hoverTrigger(canvasElement);
			await waitFor(() => {
				const tooltip = screen.getByRole("dialog");
				expect(tooltip).toHaveTextContent("alice");
				expect(tooltip).toHaveTextContent("Admin");
			});
		});
	},
};

export const SingleGroup: Story = {
	args: {
		sharedWith: [mockGroup("Engineering")],
	},
	play: async ({ canvasElement, step }) => {
		await step("activate hover trigger", async () => {
			await hoverTrigger(canvasElement);
			await waitFor(() =>
				expect(screen.getByRole("dialog")).toHaveTextContent("Engineering"),
			);
		});
	},
};

// Tab focus also opens the tooltip. The focus ring outlines the full trigger,
// which must be at least 24px (WCAG 2.5.8).
export const TriggerFocused: Story = {
	args: {
		sharedWith: [mockUser("alice")],
	},
	play: async () => {
		await userEvent.tab();
	},
};

// Tab from the trigger focuses the capped list so keyboard users can scroll it.
export const ListFocused: Story = {
	args: {
		sharedWith: [
			mockUser("alice", ["admin"]),
			mockUser("bob"),
			mockGroup("Engineering"),
		],
	},
	play: async () => {
		await userEvent.tab();
		await screen.findByRole("dialog");
		await userEvent.tab();
	},
};

export const UsersAndGroups: Story = {
	args: {
		sharedWith: [
			mockGroup("Engineering"),
			mockUser("alice", ["admin"]),
			mockGroup("DevOps", ["admin"]),
			mockUser("bob"),
		],
	},
	play: async ({ canvasElement, step }) => {
		await step("activate hover trigger", async () => {
			await hoverTrigger(canvasElement);
			await waitFor(() => {
				const tooltip = screen.getByRole("dialog");
				expect(tooltip).toHaveTextContent("alice");
				expect(tooltip).toHaveTextContent("bob");
				expect(tooltip).toHaveTextContent("Engineering");
				expect(tooltip).toHaveTextContent("DevOps");
			});
		});
	},
};

export const ManyActors: Story = {
	args: {
		sharedWith: [
			mockUser("alice", ["admin"]),
			mockUser("bob", ["admin"]),
			mockUser("charlie"),
			mockGroup("QA"),
			mockGroup("HR"),
			mockGroup("Finance"),
			mockGroup("Marketing"),
			mockGroup("Sales"),
			mockUser("david"),
			mockUser("eve"),
			mockUser("frank"),
			mockGroup("Engineering"),
			mockGroup("DevOps"),
			mockGroup("Platform", ["admin"]),
			mockGroup("Security", ["admin"]),
			mockGroup("IT"),
			mockGroup("Legal"),
			mockGroup("Customer Support"),
			mockGroup("Product"),
		],
	},
	play: async ({ canvasElement, step }) => {
		await step("activate hover trigger", async () => {
			await hoverTrigger(canvasElement);
			await waitFor(() =>
				expect(screen.getByRole("dialog")).toHaveTextContent(
					"Workspace permissions",
				),
			);
		});
	},
};
