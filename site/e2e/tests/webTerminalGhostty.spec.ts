import { randomUUID } from "node:crypto";
import {
	type BrowserContext,
	expect,
	type Locator,
	type Page,
	test,
} from "@playwright/test";
import { ghosttyWebTests } from "../constants";
import {
	createTemplate,
	createWorkspace,
	login,
	openTerminalWindow,
	startAgent,
	stopAgent,
} from "../helpers";
import { beforeCoderTest } from "../hooks";

// Links point at a reserved TLD that the test intercepts, so activating them
// never leaves the browser.
const linkHost = "ghostty-e2e.invalid";
const linkOrigin = `https://${linkHost}`;

// A point a few cells into the first row, inside any URL printed there. The
// default 16px font makes cells wider than 8px and taller than 16px.
const firstRowPoint = { x: 40, y: 8 };

test.skip(!ghosttyWebTests, "Requires CODER_E2E_GHOSTTY_WEB=1");

test.beforeEach(async ({ page }) => {
	beforeCoderTest(page);
	await login(page);
});

// Ghostty draws into a canvas inside the element it makes contenteditable.
// xterm never renders this structure, so finding it also rules out the xterm
// fallback.
const waitForGhostty = async (terminal: Page): Promise<Locator> => {
	await terminal.waitForSelector('[data-status="connected"]', {
		state: "visible",
		timeout: 30_000,
	});
	const canvas = terminal
		.getByTestId("terminal")
		.locator('[contenteditable="true"][aria-label="Terminal input"] > canvas');
	await expect(canvas).toBeVisible();
	return canvas;
};

const runCommand = async (terminal: Page, canvas: Locator, command: string) => {
	await canvas.click();
	await terminal.keyboard.type(command);
	await terminal.keyboard.press("Enter");
};

// Ghostty shows a pointer cursor only while hovering a detected link, so the
// cursor on the first row reveals whether the shell's output has rendered a
// link there. Ghostty rechecks only on pointer movement, so alternate between
// two nearby cells. Returns the point that showed the expected cursor.
const hoverFirstRowUntil = async (
	canvas: Locator,
	cursor: "pointer" | "text",
) => {
	let point = firstRowPoint;
	await expect(async () => {
		point = {
			x: point.x === firstRowPoint.x ? firstRowPoint.x + 12 : firstRowPoint.x,
			y: firstRowPoint.y,
		};
		await canvas.hover({ position: point });
		await expect(canvas).toHaveCSS("cursor", cursor, { timeout: 500 });
	}).toPass({ timeout: 15_000 });
	return point;
};

// Prints a URL alone on the first row and opens it with a plain click. The
// typed scheme is split by quotes, so only the shell's output is a link, and
// the trailing typo only disappears if Backspace reaches the PTY.
const printAndOpenLink = async (
	context: BrowserContext,
	terminal: Page,
	canvas: Locator,
	path: string,
	expectedURL: string,
) => {
	await canvas.click();
	await terminal.keyboard.type(
		`printf '\\033[2J\\033[H%s\\n' "http""s://${linkHost}/${path}"x`,
	);
	await terminal.keyboard.press("Backspace");
	await terminal.keyboard.press("Enter");

	const point = await hoverFirstRowUntil(canvas, "pointer");
	const popupPromise = context.waitForEvent("page");
	await canvas.click({ position: point });
	const popup = await popupPromise;
	await popup.waitForURL(expectedURL);
	await popup.close();
};

test("web terminal with Ghostty", async ({ context, page }) => {
	await context.route(`${linkOrigin}/**`, (route) =>
		route.fulfill({ status: 200, contentType: "text/plain", body: "ok" }),
	);

	const token = randomUUID();
	const template = await createTemplate(page, {
		graph: [
			{
				graph: {
					resources: [
						{
							agents: [
								{
									token,
									displayApps: { webTerminal: true },
									order: 0,
								},
							],
						},
					],
				},
			},
		],
	});
	const workspaceName = await createWorkspace(page, template);
	const agent = await startAgent(page, token);
	try {
		const terminal = await openTerminalWindow(page, context, workspaceName);
		let canvas = await waitForGhostty(terminal);

		// The marker lives only in this shell, so seeing it after a reload
		// proves the page reattached to the same PTY session.
		const marker = randomUUID();
		await runCommand(terminal, canvas, `GHOSTTY_E2E_MARKER=${marker}`);
		await printAndOpenLink(
			context,
			terminal,
			canvas,
			"$GHOSTTY_E2E_MARKER/typed",
			`${linkOrigin}/${marker}/typed`,
		);

		// Clear the link before reloading so the replayed screen cannot be
		// mistaken for output typed after the reload.
		await runCommand(terminal, canvas, `printf '\\033[2J\\033[H'`);
		await hoverFirstRowUntil(canvas, "text");

		// The page records the reconnection token in the URL once connected.
		await expect(terminal).toHaveURL(/[?&]reconnect=/);
		await terminal.reload();
		await terminal.getByRole("button", { name: "Run command" }).click();
		canvas = await waitForGhostty(terminal);

		await printAndOpenLink(
			context,
			terminal,
			canvas,
			"$GHOSTTY_E2E_MARKER/reloaded",
			`${linkOrigin}/${marker}/reloaded`,
		);
	} finally {
		await stopAgent(agent);
	}
});
