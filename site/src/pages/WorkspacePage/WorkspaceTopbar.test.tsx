import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import dayjs from "dayjs";
import { MockWorkspace } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./WorkspaceTopbar.stories";

const { Connected } = composeStories(stories);

test.each([
	{ scenario: "no maximum", maximum: undefined },
	{ scenario: "a distant maximum", maximum: 8 },
])(
	"toggles the schedule link in the tab order with $scenario",
	async ({ maximum }) => {
		const user = userEvent.setup();
		const now = dayjs();
		render(
			<Connected
				workspace={{
					...MockWorkspace,
					last_used_at: now.toISOString(),
					latest_build: {
						...MockWorkspace.latest_build,
						deadline: now.add(maximum ? 1 : 8, "hour").toISOString(),
						max_deadline: maximum
							? now.add(maximum, "hour").toISOString()
							: undefined,
					},
				}}
			/>,
		);
		const schedule = await screen.findByRole("button", { name: "Schedule" });

		await user.click(schedule);
		await user.tab();
		expect(screen.getByRole("link", { name: /stop in/i })).toHaveFocus();

		await user.tab({ shift: true });
		await user.keyboard("{Enter}");
		await user.tab();
		expect(screen.getByRole("button", { name: "Stop" })).toHaveFocus();
	},
);
