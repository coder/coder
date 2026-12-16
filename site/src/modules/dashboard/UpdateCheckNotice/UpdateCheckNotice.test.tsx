import {
	render,
	screen,
	waitForElementToBeRemoved,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Toaster } from "#/components/Toaster/Toaster";
import { MockUpdateCheck } from "#/testHelpers/entities";
import { UpdateCheckNotice } from "./UpdateCheckNotice";

const renderNotice = (onDismiss: () => void) =>
	render(
		<>
			<Toaster />
			<UpdateCheckNotice
				version={MockUpdateCheck.version}
				releaseNotesUrl={MockUpdateCheck.url}
				onDismiss={onDismiss}
			/>
		</>,
	);

it("calls onDismiss when the toast is closed", async () => {
	const onDismiss = vi.fn();
	renderNotice(onDismiss);

	await userEvent.click(
		await screen.findByRole("button", { name: "Close toast" }),
	);

	await vi.waitFor(() => expect(onDismiss).toHaveBeenCalledOnce());
});

it("does not call onDismiss when the notice unmounts", async () => {
	const onDismiss = vi.fn();
	const { rerender } = renderNotice(onDismiss);
	const closeButton = await screen.findByRole("button", {
		name: "Close toast",
	});

	rerender(<Toaster />);

	await waitForElementToBeRemoved(closeButton);
	expect(onDismiss).not.toHaveBeenCalled();
});
