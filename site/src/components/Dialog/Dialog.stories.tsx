import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Button } from "#/components/Button/Button";
import { toast } from "#/components/Toaster/toast";
import { withToaster } from "#/testHelpers/storybook";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
	DialogTrigger,
} from "./Dialog";

const meta: Meta<typeof Dialog> = {
	title: "components/Dialog",
	component: Dialog,
	args: {
		children: (
			<>
				<DialogTrigger asChild>
					<Button>Open Dialog</Button>
				</DialogTrigger>
				<DialogContent>
					<DialogHeader>
						<DialogTitle>Example Dialog Title</DialogTitle>
						<DialogDescription>Dialog Description text</DialogDescription>
					</DialogHeader>
					<DialogFooter>
						<Button>Ok</Button>
					</DialogFooter>
				</DialogContent>
			</>
		),
	},
};

export default meta;
type Story = StoryObj<typeof Dialog>;

export const OpenDialog: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const trigger = canvas.getByRole("button", { name: "Open Dialog" });

		await userEvent.click(trigger);
		await expect(body.getByRole("dialog")).toHaveAttribute(
			"data-state",
			"open",
		);

		await userEvent.keyboard("{Escape}");
		await waitFor(() => {
			expect(body.queryByRole("dialog")).not.toBeInTheDocument();
		});

		await userEvent.click(trigger);
		await expect(body.getByRole("dialog")).toHaveAttribute(
			"data-state",
			"open",
		);
	},
};

// A toast taller than the viewport, as at 400% zoom, stays on screen and
// scrolls over an open dialog.
export const WithTallToast: Story = {
	decorators: [withToaster],
	parameters: {
		pixel: { matrix: { viewports: ["phone"] } },
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Open Dialog" }),
		);
		toast.error("Cannot add the same user to a group twice!", {
			description: Array.from(
				{ length: 12 },
				(_, i) =>
					`insert group member ${i + 1}: pq: duplicate key value violates unique constraint "group_members_user_id_group_id_key"`,
			).join(" "),
		});
	},
};
