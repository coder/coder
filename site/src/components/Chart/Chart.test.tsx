import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChartActivePoint, ChartContainer } from "./Chart";

// Stands in for a recharts chart: a focusable `<svg>` that renders the active
// point named `point`, or nothing when no point is active.
const TestChart: React.FC<{ point?: string }> = ({ point }) => (
	<>
		<button type="button">Outside</button>
		<ChartContainer config={{}}>
			<svg role="group" aria-label="Chart" tabIndex={-1}>
				{point && (
					<ChartActivePoint label={point}>
						<circle r={4} />
					</ChartActivePoint>
				)}
			</svg>
		</ChartContainer>
	</>
);

const getChart = () => screen.getByRole("group", { name: "Chart" });
const getPoint = (name: string) => screen.getByRole("img", { name });

describe("ChartActivePoint", () => {
	it("moves focus from the chart to the active point", async () => {
		const { rerender } = render(<TestChart />);
		act(() => getChart().focus());

		rerender(<TestChart point="A" />);
		expect(getPoint("A")).toHaveFocus();
		await act(async () => rerender(<TestChart point="B" />));
		expect(getPoint("B")).toHaveFocus();

		// Returning from outside shows the same point, so nothing remounts.
		act(() => screen.getByRole("button", { name: "Outside" }).focus());
		act(() => getChart().focus());
		expect(getPoint("B")).toHaveFocus();
	});

	it("does not take focus from outside the chart", () => {
		const { rerender } = render(<TestChart />);
		rerender(<TestChart point="A" />);
		expect(document.body).toHaveFocus();

		const outside = screen.getByRole("button", { name: "Outside" });
		act(() => outside.focus());
		rerender(<TestChart point="B" />);
		expect(outside).toHaveFocus();
	});

	it("stays on the chart after Shift+Tab until the next key press", async () => {
		const user = userEvent.setup();
		const { rerender } = render(<TestChart />);
		act(() => getChart().focus());
		rerender(<TestChart point="A" />);

		// Shift+Tab from the point, then recharts shows its keyboard point.
		act(() => getChart().focus());
		rerender(<TestChart point="B" />);
		expect(getChart()).toHaveFocus();

		await user.keyboard("{ArrowRight}");
		rerender(<TestChart point="C" />);
		expect(getPoint("C")).toHaveFocus();
	});
});
