import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import { TrialActivePanel } from "./TrialActivePanel";

describe("TrialActivePanel", () => {
	it.each([undefined, 0, -3])(
		"omits the remaining-days heading when daysRemaining is %s",
		(daysRemaining) => {
			render(<TrialActivePanel daysRemaining={daysRemaining} />);

			expect(screen.queryByRole("heading")).toBeNull();
			expect(screen.queryByText(/remaining/i)).toBeNull();
			expect(screen.queryByText(/NaN|undefined|-3/)).toBeNull();
		},
	);

	it.each([
		{ daysRemaining: 1, expected: "1 day remaining" },
		{ daysRemaining: 23, expected: "23 days remaining" },
	])(
		"formats the heading for $daysRemaining day(s) remaining",
		({ daysRemaining, expected }) => {
			render(<TrialActivePanel daysRemaining={daysRemaining} />);

			expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
				expected,
			);
		},
	);
});
