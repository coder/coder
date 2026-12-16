import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { Button } from "#/components/Button/Button";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./BuildLogsDrawer.stories";

const { CloseWithButton } = composeStories(stories);

const DrawerWithOpener: React.FC = () => {
	const [open, setOpen] = useState(false);
	const openerRef = useRef<HTMLButtonElement>(null);

	return (
		<>
			<Button ref={openerRef} onClick={() => setOpen(true)}>
				Show build logs
			</Button>
			<CloseWithButton
				open={open}
				onClose={() => setOpen(false)}
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					openerRef.current?.focus();
				}}
			/>
		</>
	);
};

describe("BuildLogsDrawer", () => {
	it("restores focus to the opener via onCloseAutoFocus when closed", async () => {
		const user = userEvent.setup();
		renderComponent(<DrawerWithOpener />);

		const opener = screen.getByRole("button", { name: "Show build logs" });
		await user.click(opener);
		await screen.findByRole("heading", { name: "Creating template..." });

		await user.click(screen.getByRole("button", { name: "Close build logs" }));

		await waitFor(() => {
			expect(opener).toHaveFocus();
		});
	});
});
