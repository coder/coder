import { renderHook, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import { MockChat, MockTemplateDraft } from "#/testHelpers/chatEntities";
import { mockAxiosError } from "#/testHelpers/entities";
import { createQueryWrapper } from "#/testHelpers/renderHelpers";
import { useSessionState } from "./useTemplateSession";

const renderSessionState = () =>
	renderHook(() => useSessionState(MockChat.id), {
		wrapper: createQueryWrapper(),
	});

describe("useSessionState", () => {
	beforeEach(() => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(MockChat);
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [],
			queued_messages: [],
			has_more: false,
		});
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockResolvedValue(
			MockTemplateDraft,
		);
		vi.spyOn(API.experimental, "getChatTemplateDraftFiles").mockResolvedValue({
			files: {},
		});
	});

	it("drops the error of the refused files read once the draft says access is lost", async () => {
		const refused = mockAxiosError({
			status: 403,
			message: "You can no longer edit this template.",
		});
		const draftRead = Promise.withResolvers<never>();
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockReturnValue(
			draftRead.promise,
		);
		vi.spyOn(API.experimental, "getChatTemplateDraftFiles").mockRejectedValue(
			refused,
		);
		const { result } = renderSessionState();
		// The files are refused first, so their error is in hand when the
		// draft answers.
		await waitFor(() => expect(result.current.loadError).toBe(refused));

		draftRead.reject(refused);

		await waitFor(() => expect(result.current.accessLost).toBe(true));
		expect(result.current.loadError).toBeUndefined();
	});

	it("leaves the stored detail out of the error of a chat that stopped", async () => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue({
			...MockChat,
			status: "error",
			last_error: {
				message: "Authentication with the provider failed.",
				detail: 'POST "https://gateway.example.com/v1/messages": 403 Forbidden',
				kind: "auth",
				retryable: false,
			},
		});
		const { result } = renderSessionState();

		await waitFor(() =>
			expect(result.current.chatError).toEqual({
				message: "Authentication with the provider failed.",
				kind: "auth",
			}),
		);
	});
});
