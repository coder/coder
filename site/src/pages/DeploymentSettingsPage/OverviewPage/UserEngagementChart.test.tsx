import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import { UserEngagementChart } from "./UserEngagementChart";

const data = [
	{ date: "1/1/2024", users: 140 },
	{ date: "1/2/2024", users: 175 },
	{ date: "1/3/2024", users: 120 },
	{ date: "1/4/2024", users: 195 },
	{ date: "1/5/2024", users: 230 },
	{ date: "1/6/2024", users: 130 },
	{ date: "1/7/2024", users: 210 },
];

describe("UserEngagementChart", () => {
	beforeEach(() => {
		// jsdom reports 0x0 rects and offsetWidth=0; Recharts needs non-zero container dimensions for ResponsiveContainer and AccessibilityManager coordinate scaling.
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 800, 256),
		);
		vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(800);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("announces each day via keyboard navigation and chart accessibility metadata", async () => {
		const user = userEvent.setup();
		render(<UserEngagementChart data={data} />);

		const chart = await screen.findByRole("group", { name: "User engagement" });
		expect(chart).toHaveAttribute("aria-roledescription", "chart");
		expect(chart.querySelector(":scope > desc")).toHaveTextContent(
			/^Daily engaged users from .+ to .+\. Use the left and right arrow keys/,
		);
		expect(screen.queryByRole("application")).toBeNull();

		const liveRegion = screen.getByRole("status");
		expect(liveRegion).toBeEmptyDOMElement();

		act(() => {
			chart.focus();
		});
		expect(chart).toHaveFocus();
		await waitFor(() => expect(liveRegion).toHaveTextContent(/^140 users /));
		expect(screen.getByRole("img", { name: /^140 users, / })).toHaveAttribute(
			"aria-label",
			expect.stringMatching(/^140 users, /),
		);

		await user.keyboard("{ArrowRight}");
		await waitFor(() => expect(liveRegion).toHaveTextContent(/^175 users /));
		expect(screen.getByRole("img", { name: /^175 users, / })).toHaveAttribute(
			"aria-label",
			expect.stringMatching(/^175 users, /),
		);
	});
});
