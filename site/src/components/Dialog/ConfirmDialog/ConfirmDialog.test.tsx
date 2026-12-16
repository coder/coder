import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./ConfirmDialog.stories";

const { Example, InfoDialog } = composeStories(stories);

describe("ConfirmDialog", () => {
	it("calls onClose when Cancel is clicked on a delete dialog", async () => {
		const user = userEvent.setup();
		const onClose = vi.fn();
		const onConfirm = vi.fn();
		render(<Example onClose={onClose} onConfirm={onConfirm} />);

		await user.click(await screen.findByRole("button", { name: "Cancel" }));

		expect(onClose).toHaveBeenCalledTimes(1);
		expect(onConfirm).not.toHaveBeenCalled();
	});

	it("hides Cancel by default and calls onConfirm when OK is clicked on an info dialog", async () => {
		const user = userEvent.setup();
		const onClose = vi.fn();
		const onConfirm = vi.fn();
		render(
			<InfoDialog
				hideCancel={undefined}
				onClose={onClose}
				onConfirm={onConfirm}
			/>,
		);

		const okButton = await screen.findByRole("button", { name: "OK" });
		expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();

		await user.click(okButton);

		expect(onConfirm).toHaveBeenCalledTimes(1);
		expect(onClose).not.toHaveBeenCalled();
	});
});
