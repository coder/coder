import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { Table, TableBody } from "#/components/Table/Table";
import { MockSession } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { ListSessionsRow } from "./ListSessionsRow";

const mockMultiProviderSession = {
	...MockSession,
	providers: ["anthropic", "openai", "copilot"],
};

const mockUnmonitoredSession = { ...MockSession, network_calls: undefined };

const mockUnmonitoredLoginSession = {
	...mockUnmonitoredSession,
	last_prompt: "Fix the login bug",
};

const mockUnmonitoredNotesSession = {
	...mockUnmonitoredSession,
	last_prompt: "Write release notes",
};

const mockUnmonitoredPromptlessSession = {
	...mockUnmonitoredSession,
	last_prompt: undefined,
	last_active_at: "2026-08-12T12:00:00Z",
};

const renderMultiProviderRow = () => {
	const onClick = vi.fn();
	renderComponent(
		<Table>
			<TableBody>
				<ListSessionsRow session={mockMultiProviderSession} onClick={onClick} />
			</TableBody>
		</Table>,
	);
	return onClick;
};

const getCountBadge = () => screen.getByRole("button", { name: "3 providers" });

describe("count badge inside the clickable session row", () => {
	it("pins the list on click, and neither the badge nor the list opens the row", async () => {
		const user = userEvent.setup();
		const onClick = renderMultiProviderRow();

		await user.click(getCountBadge());
		await user.unhover(getCountBadge());
		await user.click(await screen.findByRole("dialog"));
		expect(getCountBadge()).toHaveAttribute("aria-expanded", "true");
		expect(onClick).not.toHaveBeenCalled();
	});
});

describe("network requests badge inside the clickable session row", () => {
	it("opens the row when the badge named by its counts is clicked", async () => {
		const user = userEvent.setup();
		const onClick = renderMultiProviderRow();

		await user.click(
			screen.getByRole("button", { name: "Network requests: 23, blocked: 2" }),
		);
		expect(onClick).toHaveBeenCalledTimes(1);
	});
});

describe("last prompt tooltip inside the clickable session row", () => {
	it("keeps clicks inside the tooltip from opening the row", async () => {
		const user = userEvent.setup();
		const onClick = renderMultiProviderRow();

		await user.hover(screen.getByText(MockSession.last_prompt ?? ""));
		await user.click(await screen.findByRole("tooltip"));
		expect(onClick).not.toHaveBeenCalled();
	});
});

describe("network monitoring info buttons in a list of sessions", () => {
	it("names each button after its session's prompt", () => {
		renderComponent(
			<Table>
				<TableBody>
					<ListSessionsRow session={mockUnmonitoredLoginSession} />
					<ListSessionsRow session={mockUnmonitoredNotesSession} />
				</TableBody>
			</Table>,
		);

		const [first, second] = screen.getAllByRole("button", {
			name: /^About network monitoring/,
		});
		expect(first).toHaveAccessibleName(
			"About network monitoring for prompt: Fix the login bug",
		);
		expect(second).toHaveAccessibleName(
			"About network monitoring for prompt: Write release notes",
		);
	});

	it("names a prompt-less session's button after its last activity", () => {
		renderComponent(
			<Table>
				<TableBody>
					<ListSessionsRow session={mockUnmonitoredPromptlessSession} />
				</TableBody>
			</Table>,
		);

		expect(
			screen.getByRole("button", { name: /^About network monitoring/ }),
		).toHaveAccessibleName(
			expect.stringMatching(
				/^About network monitoring for session last active \w{3} \d{1,2}, 2026 \d{1,2}:\d{2} [AP]M$/,
			),
		);
	});
});
