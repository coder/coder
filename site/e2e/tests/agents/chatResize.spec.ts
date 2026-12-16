import { expect, test, type WebSocketRoute } from "@playwright/test";
import type { ChatMessage, ChatStreamEvent } from "#/api/typesGenerated";
import { MockChat, MockChatMessage } from "#/testHelpers/chatEntities";
import { getCurrentOrgId, setupApiCalls } from "../../api";
import { login } from "../../helpers";
import { beforeCoderTest } from "../../hooks";

test("a resize that clamps the chat to the bottom does not resume following", async ({
	page,
}) => {
	beforeCoderTest(page);
	await login(page);
	await setupApiCalls(page);
	await page.setViewportSize({ width: 490, height: 700 });

	const mockChat = { ...MockChat, organization_id: await getCurrentOrgId() };
	const chatPath = `/api/v2/chats/${mockChat.id}`;
	const reply = "This reply wraps across many lines. ".repeat(50);
	const mockReply = {
		...MockChatMessage,
		id: 2,
		role: "assistant",
		content: [{ type: "text", text: reply }],
	} satisfies ChatMessage;
	const mockPrompt = {
		...MockChatMessage,
		id: 3,
		content: [{ type: "text", text: "Keep this prompt in view." }],
	} satisfies ChatMessage;
	await page.route(chatPath, (route) => route.fulfill({ json: mockChat }));
	await page.route(`**${chatPath}/prompts*`, (route) =>
		route.fulfill({ json: { prompts: [] } }),
	);
	await page.route(`**${chatPath}/messages*`, (route) =>
		route.fulfill({
			json: {
				messages: [MockChatMessage, mockReply],
				queued_messages: [],
				has_more: false,
				snapshot_version: 2,
			},
		}),
	);
	const stream = Promise.withResolvers<WebSocketRoute>();
	await page.routeWebSocket(`**${chatPath}/stream*`, stream.resolve);
	await page.goto(`/agents/${mockChat.id}`, { waitUntil: "domcontentloaded" });
	const messages = page.getByRole("region", { name: "Messages" });
	await messages.getByText(reply).waitFor();
	await page.evaluate(() => document.fonts.ready);
	const socket = await stream.promise;
	const receive = async (message: typeof mockPrompt) => {
		const event: ChatStreamEvent = {
			type: "message",
			chat_id: mockChat.id,
			message,
			snapshot_version: message.id,
		};
		socket.send(JSON.stringify([event]));
		await messages
			.getByText(message.content[0].text, { exact: true })
			.waitFor();
	};
	const distanceToEnd = () =>
		messages.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop);

	const mockShortReply = {
		...mockReply,
		id: 4,
		content: [{ type: "text", text: "Okay." }],
	} satisfies ChatMessage;
	await receive(mockPrompt);
	await receive(mockShortReply);
	await expect.poll(distanceToEnd).toBeLessThan(2);
	await messages.hover();
	await page.mouse.wheel(0, -96);
	await expect.poll(distanceToEnd).toBeGreaterThan(50);

	// Rewrapping the earlier reply forces a clamp. The composer can resize
	// too, so the final position need not be exactly at the bottom.
	const readingPosition = await messages.evaluate((el) => el.scrollTop);
	await page.setViewportSize({ width: 1200, height: 700 });
	await expect
		.poll(() => messages.evaluate((el) => el.scrollHeight - el.clientHeight))
		.toBeLessThan(readingPosition);
	const mockRemotePrompt = {
		...MockChatMessage,
		id: 5,
		content: [{ type: "text", text: "A turn from another window." }],
	} satisfies ChatMessage;
	const mockLongReply = {
		...mockReply,
		id: 6,
		content: [{ type: "text", text: `${reply}Done.` }],
	} satisfies ChatMessage;
	await receive(mockRemotePrompt);
	await receive(mockLongReply);
	await expect.poll(distanceToEnd).toBeGreaterThan(50);
	await expect(messages.getByText(mockPrompt.content[0].text)).toBeInViewport();

	await messages.hover();
	await page.mouse.wheel(0, await distanceToEnd());
	await expect.poll(distanceToEnd).toBeLessThan(2);
	const mockNextPrompt = {
		...MockChatMessage,
		id: 7,
		content: [{ type: "text", text: "Another turn." }],
	} satisfies ChatMessage;
	await receive(mockNextPrompt);
	await expect.poll(distanceToEnd).toBeLessThan(2);
});
