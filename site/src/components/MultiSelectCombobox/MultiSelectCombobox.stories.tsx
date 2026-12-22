import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import { MultiSelectCombobox } from "./MultiSelectCombobox";

const organizations = [MockOrganization, MockOrganization2];

const meta: Meta<typeof MultiSelectCombobox> = {
	title: "components/MultiSelectCombobox",
	component: MultiSelectCombobox,
	args: {
		hidePlaceholderWhenSelected: true,
		placeholder: "Select organization",
		emptyIndicator: (
			<p className="text-center text-md text-content-primary">
				All organizations selected
			</p>
		),
		options: organizations.map((org) => ({
			label: org.display_name,
			value: org.id,
		})),
	},
};

export default meta;
type Story = StoryObj<typeof MultiSelectCombobox>;

export const Default: Story = {};

export const OpenCombobox: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await canvas.findByRole("option", { name: "My Organization" });
		await canvas.findByRole("option", { name: "My Organization 2" });
	},
};

export const OpensNearBottomOfViewport: Story = {
	args: {
		options: Array.from({ length: 8 }, (_, index) => ({
			label: `Option ${index}`,
			value: `option-${index}`,
		})),
	},
	decorators: [
		(Story) => (
			<div className="py-[100vh]">
				<Story />
			</div>
		),
	],
	play: async ({ canvas }) => {
		const input = canvas.getByPlaceholderText("Select organization");
		input.scrollIntoView({ block: "end" });
		await userEvent.click(input);
		const list = await canvas.findByRole("listbox");
		await waitFor(() =>
			expect(list.getBoundingClientRect().bottom).toBeLessThanOrEqual(
				window.innerHeight,
			),
		);
	},
};

export const KeepsScrollPositionAfterPicking: Story = {
	args: {
		options: Array.from({ length: 30 }, (_, index) => ({
			label: `Option ${index}`,
			value: `option-${index}`,
		})),
	},
	play: async ({ canvas }) => {
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		const list = await canvas.findByRole("listbox");
		list.scrollTop = 300;
		await userEvent.click(canvas.getByRole("option", { name: "Option 15" }));
		await canvas.findByRole("button", { name: "Remove Option 15" });
		expect(list.scrollTop).toBe(300);
	},
};

export const WithIcons: Story = {
	args: {
		options: organizations.map((org) => ({
			label: org.display_name,
			value: org.id,
			icon: org.icon,
		})),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await canvas.findByText("My Organization");
	},
};

export const WithSelectedIcons: Story = {
	args: {
		value: organizations.map((org) => ({
			label: org.display_name,
			value: org.id,
			icon: org.icon,
		})),
	},
};

export const SelectComboboxItem: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization" }),
		);
	},
};

export const SelectAllComboboxItems: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization" }),
		);
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization 2" }),
		);
	},
};

export const ClearFirstSelectedItem: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization" }),
		);
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization 2" }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Remove My Organization" }),
		);
	},
};

export const ClearAllComboboxItems: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Select organization"));
		await userEvent.click(
			canvas.getByRole("option", { name: "My Organization" }),
		);
		await userEvent.click(canvas.getByRole("button", { name: "Clear all" }));
	},
};

export const WithGroups: Story = {
	args: {
		placeholder: "Make a playlist",
		groupBy: "album",
		options: [
			{
				label: "Photo Facing Water",
				value: "photo-facing-water",
				album: "Papillon",
				icon: "/emojis/1f301.png",
			},
			{
				label: "Mercurial",
				value: "mercurial",
				album: "Papillon",
				icon: "/emojis/1fa90.png",
			},
			{
				label: "Merging",
				value: "merging",
				album: "Papillon",
				icon: "/lol-not-a-real-image.png",
			},
			{
				label: "Flacks",
				value: "flacks",
				album: "aBliss",
				// intentionally omitted icon
			},
			{
				label: "aBliss",
				value: "abliss",
				album: "aBliss",
				// intentionally omitted icon
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByPlaceholderText("Make a playlist"));
		await canvas.findByText("Papillon");
	},
};
