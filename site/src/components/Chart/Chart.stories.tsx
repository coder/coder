import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	Area,
	AreaChart,
	CartesianGrid,
	Dot,
	type DotProps,
	XAxis,
	YAxis,
} from "recharts";
import { userEvent, within } from "storybook/test";
import {
	ChartActivePoint,
	type ChartConfig,
	ChartContainer,
	ChartTooltip,
	ChartTooltipContent,
} from "./Chart";

const chartData = [
	{ month: "January", users: 186 },
	{ month: "February", users: 305 },
	{ month: "March", users: 237 },
	{ month: "April", users: 73 },
	{ month: "May", users: 209 },
	{ month: "June", users: 214 },
];

const chartConfig = {
	users: {
		label: "Users",
		color: "hsl(var(--highlight-purple))",
	},
} satisfies ChartConfig;

type ChartStoryArgs = Pick<
	React.ComponentProps<typeof ChartTooltipContent>,
	"indicator"
>;

const meta: Meta<ChartStoryArgs> = {
	title: "components/Chart",
	render: ({ indicator = "dot" }) => {
		return (
			<ChartContainer config={chartConfig}>
				<AreaChart
					accessibilityLayer
					role="group"
					aria-roledescription="chart"
					title="Users"
					data={chartData}
					margin={{
						left: 12,
						right: 12,
					}}
				>
					<CartesianGrid vertical={false} />
					<XAxis
						dataKey="month"
						tickLine={false}
						axisLine={false}
						tickMargin={8}
						tickFormatter={(value) => value.slice(0, 3)}
					/>
					<YAxis
						dataKey="users"
						tickLine={false}
						axisLine={false}
						tickMargin={8}
						tickFormatter={(value: number) => value.toLocaleString()}
					/>
					<ChartTooltip
						cursor={false}
						content={(props) => (
							<ChartTooltipContent {...props} indicator={indicator} />
						)}
					/>
					<Area
						dataKey="users"
						type="natural"
						fill="var(--color-users)"
						fillOpacity={0.4}
						stroke="var(--color-users)"
						stackId="a"
						activeDot={({
							payload,
							...props
						}: DotProps & { payload: (typeof chartData)[number] }) => (
							<ChartActivePoint
								label={`${payload.users} users, ${payload.month}`}
							>
								<Dot {...props} />
							</ChartActivePoint>
						)}
					/>
				</AreaChart>
			</ChartContainer>
		);
	},
};

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const chart = await canvas.findByRole("group", { name: "Users" });
		chart.focus();
		await canvas.findByRole("img", { name: "186 users, January" });
	},
};

// recharts reads page coordinates, which user-event does not derive.
const hoverLastPoint = (chart: Element) => {
	// (chartFractionX, chartFractionY) represents a point on the chart that
	// would display a tooltip for the rightmost data point on mouseover
	const chartFractionX = 0.95;
	const chartFractionY = 0.6;
	const { left, top, width, height } = chart.getBoundingClientRect();
	const pageX = left + width * chartFractionX + window.scrollX;
	const pageY = top + height * chartFractionY + window.scrollY;
	return userEvent.pointer({ target: chart, coords: { pageX, pageY } });
};

// The highlight follows the pointer after keyboard focus moved into the chart.
export const HoveredAfterKeyboard: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const chart = await canvas.findByRole("group", { name: "Users" });
		chart.focus();
		await userEvent.keyboard("{ArrowRight}");
		await hoverLastPoint(chart);
		await canvas.findByRole("img", { name: "214 users, June" });
	},
};

// Keyboard focus stays in the chart, so its point returns when the pointer
// leaves.
export const KeyboardFocusAfterPointerLeaves: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const chart = await canvas.findByRole("group", { name: "Users" });
		chart.focus();
		await userEvent.keyboard("{ArrowRight}");
		await hoverLastPoint(chart);
		await userEvent.unhover(chart);
		await canvas.findByRole("img", { name: "305 users, February" });
	},
};

export const DashedTooltip: Story = {
	args: { indicator: "dashed" },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const chart = await canvas.findByRole("group", { name: "Users" });
		chart.focus();
		await canvas.findByText("186");
	},
};

export const TooltipHovered: Story = {
	play: async ({ canvasElement, step }) => {
		const canvas = within(canvasElement);

		await step("show the tooltip for the first data point", async () => {
			// Wait for the chart to mount so it can receive focus.
			await canvas.findByRole("group", { name: "Users" });
			await userEvent.tab();
			await userEvent.keyboard("{ArrowRight}");
		});

		await step("move the pointer onto the tooltip", async () => {
			await userEvent.hover(await canvas.findByText("February"));
		});
	},
};
