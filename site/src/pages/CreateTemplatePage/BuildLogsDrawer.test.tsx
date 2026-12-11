import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { Button } from "#/components/Button/Button";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { BuildLogsDrawer } from "./BuildLogsDrawer";

const DrawerWithOpener: React.FC = () => {
	const [open, setOpen] = useState(false);
	const openerRef = useRef<HTMLButtonElement>(null);

	return (
		<>
			<Button ref={openerRef} onClick={() => setOpen(true)}>
				Show build logs
			</Button>
			<BuildLogsDrawer
				open={open}
				onClose={() => setOpen(false)}
				onFillVariables={vi.fn()}
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					openerRef.current?.focus();
				}}
				error={undefined}
				templateVersion={undefined}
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
