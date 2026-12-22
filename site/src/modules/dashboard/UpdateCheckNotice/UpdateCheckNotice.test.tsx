import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockUpdateCheck } from "#/testHelpers/entities";
import { UpdateCheckNotice } from "./UpdateCheckNotice";

it("calls onDismiss when the dismiss button is clicked", async () => {
	const onDismiss = vi.fn();
	render(
		<UpdateCheckNotice
			version={MockUpdateCheck.version}
			releaseNotesUrl={MockUpdateCheck.url}
			onDismiss={onDismiss}
		/>,
	);

	await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));

	expect(onDismiss).toHaveBeenCalledOnce();
});
