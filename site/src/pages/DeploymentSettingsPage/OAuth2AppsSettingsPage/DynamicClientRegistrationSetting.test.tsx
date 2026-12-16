import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./DynamicClientRegistrationSetting.stories";

const { Disabled, Updating } = composeStories(stories);

describe("DynamicClientRegistrationSetting", () => {
	it("ignores Enter while updating, then requires confirmation and restores focus", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const { rerender } = renderComponent(<Updating onChange={onChange} />);
		const trigger = screen.getByRole("button", { name: "Enable" });

		await user.tab();
		expect(trigger).toHaveFocus();
		expect(trigger).toHaveAttribute("aria-disabled", "true");
		await user.keyboard("{Enter}");
		expect(trigger).toHaveFocus();
		expect(onChange).not.toHaveBeenCalled();

		rerender(<Updating isUpdating={false} onChange={onChange} />);
		expect(trigger).toHaveAttribute("aria-disabled", "false");
		await user.keyboard("{Enter}");
		const dialog = await screen.findByRole("dialog");
		expect(onChange).not.toHaveBeenCalled();

		await user.click(within(dialog).getByRole("button", { name: "Enable" }));
		await waitFor(() => expect(trigger).toHaveFocus());
		expect(onChange).toHaveBeenCalledExactlyOnceWith(true);
	});

	it("preserves the pending confirmation across external updates and forgets it on cancel", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const { rerender } = renderComponent(<Disabled onChange={onChange} />);
		const trigger = screen.getByRole("button", { name: "Enable" });
		await user.click(trigger);
		const cancel = await screen.findByRole("button", { name: "Cancel" });

		rerender(<Disabled enabled onChange={onChange} />);
		expect(cancel).toHaveFocus();
		await user.keyboard("{Enter}");
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "Disable" })).toHaveFocus(),
		);
		expect(onChange).not.toHaveBeenCalled();

		rerender(<Disabled onChange={onChange} />);
		expect(trigger).toHaveFocus();
		await user.keyboard("{Enter}");
		await user.click(await screen.findByRole("button", { name: "Cancel" }));
		await waitFor(() => expect(trigger).toHaveFocus());
		expect(onChange).not.toHaveBeenCalled();
	});
});
