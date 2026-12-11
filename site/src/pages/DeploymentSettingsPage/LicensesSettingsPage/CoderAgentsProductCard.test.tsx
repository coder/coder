import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import { CoderAgentsProductCard } from "./CoderAgentsProductCard";

describe("CoderAgentsProductCard", () => {
	it("opens the Total Agent Hours tooltip on keyboard focus and dismisses it on Escape", async () => {
		const user = userEvent.setup();
		render(
			<CoderAgentsProductCard
				allocation={20000}
				actual={16264.3}
				isSoftLimitReached={false}
				isExceeded={false}
				isHardLimitExceeded={false}
			/>,
		);

		await user.tab();
		expect(
			screen.getByRole("button", { name: "Total Agent Hours information" }),
		).toHaveFocus();
		expect(await screen.findByRole("tooltip")).toHaveTextContent(
			"Total agent runtime hours used out of the hours included in this license.",
		);

		await user.keyboard("{Escape}");
		await waitFor(() => {
			expect(screen.queryByRole("tooltip")).toBeNull();
		});
	});
});
