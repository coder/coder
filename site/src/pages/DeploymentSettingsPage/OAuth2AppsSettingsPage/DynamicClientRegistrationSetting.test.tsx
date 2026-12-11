import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { render } from "#/testHelpers/renderHelpers";
import { DynamicClientRegistrationSetting } from "./DynamicClientRegistrationSetting";

const DIALOG_TITLE = "Enable Dynamic Client Registration?";

describe("DynamicClientRegistrationSetting", () => {
	it("requires confirmation before calling onChange(true) and closes on confirm", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();

		render(
			<DynamicClientRegistrationSetting
				enabled={false}
				canEdit={true}
				isUpdating={false}
				onChange={onChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Enable" }));
		await screen.findByText(DIALOG_TITLE);
		expect(onChange).not.toHaveBeenCalled();

		await user.click(screen.getByTestId("confirm-button"));
		expect(onChange).toHaveBeenCalledWith(true);
		await waitFor(() => {
			expect(screen.queryByText(DIALOG_TITLE)).toBeNull();
		});
	});

	it("closes the confirmation dialog on cancel without calling onChange", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();

		render(
			<DynamicClientRegistrationSetting
				enabled={false}
				canEdit={true}
				isUpdating={false}
				onChange={onChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Enable" }));
		await screen.findByText(DIALOG_TITLE);

		await user.click(screen.getByRole("button", { name: "Cancel" }));
		await waitFor(() => {
			expect(screen.queryByText(DIALOG_TITLE)).toBeNull();
		});
		expect(onChange).not.toHaveBeenCalled();
	});

	it("keeps the button focusable but inert to Enter while updating", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();

		render(
			<DynamicClientRegistrationSetting
				enabled={false}
				canEdit={true}
				isUpdating={true}
				onChange={onChange}
			/>,
		);

		const button = screen.getByRole("button", { name: "Enable" });
		expect(button).toHaveAttribute("aria-disabled", "true");
		button.focus();
		expect(button).toHaveFocus();

		await user.keyboard("{Enter}");
		expect(onChange).not.toHaveBeenCalled();
		expect(screen.queryByText(DIALOG_TITLE)).toBeNull();
		expect(
			screen.queryByText(/permission to edit deployment configuration/),
		).toBeNull();
	});

	it("returns focus to the Enable button after confirming the dialog", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();

		render(
			<DynamicClientRegistrationSetting
				enabled={false}
				canEdit={true}
				isUpdating={false}
				onChange={onChange}
			/>,
		);

		const button = screen.getByRole("button", { name: "Enable" });
		button.focus();
		await user.keyboard("{Enter}");
		await screen.findByTestId("dialog");

		await user.click(screen.getByTestId("confirm-button"));
		await waitFor(() => {
			expect(screen.queryByTestId("dialog")).toBeNull();
		});
		await waitFor(() => {
			expect(button).toHaveFocus();
		});
	});

	it("keeps the dialog open across external enabled prop changes and does not reopen after cancel", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();

		const Harness = () => {
			const [enabled, setEnabled] = useState(false);

			return (
				<div>
					<button type="button" onClick={() => setEnabled(true)}>
						Enable externally
					</button>
					<button type="button" onClick={() => setEnabled(false)}>
						Disable externally
					</button>
					<DynamicClientRegistrationSetting
						enabled={enabled}
						canEdit={true}
						isUpdating={false}
						onChange={(next) => {
							setEnabled(next);
							onChange(next);
						}}
					/>
				</div>
			);
		};

		render(<Harness />);

		const enableExternally = screen.getByText("Enable externally");
		const disableExternally = screen.getByText("Disable externally");

		await user.click(screen.getByRole("button", { name: "Enable" }));
		await screen.findByText(DIALOG_TITLE);
		const dialog = screen.getByTestId("dialog");

		// fireEvent avoids dispatching a pointerdown outside the modal dismiss layer.
		fireEvent.click(enableExternally);
		expect(dialog).toHaveAttribute("data-state", "open");
		expect(screen.getByTestId("dialog")).toBe(dialog);

		await user.click(screen.getByRole("button", { name: "Cancel" }));
		await waitFor(() => {
			expect(screen.queryByText(DIALOG_TITLE)).toBeNull();
		});

		fireEvent.click(disableExternally);
		expect(screen.queryByText(DIALOG_TITLE)).toBeNull();
		expect(onChange).not.toHaveBeenCalled();
	});
});
