import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockAIProviderOpenAI } from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import UpdateProviderPageView from "./UpdateProviderPageView";

const renderPage = () => {
	vi.spyOn(API, "getAIProvider").mockResolvedValue(MockAIProviderOpenAI);
	return renderWithRouter(
		createMemoryRouter(
			[
				{
					path: "/ai/settings/providers/:providerId",
					element: <UpdateProviderPageView />,
				},
				{ path: "/ai/settings/models", element: <div /> },
			],
			{
				initialEntries: [`/ai/settings/providers/${MockAIProviderOpenAI.name}`],
			},
		),
	);
};

describe("UpdateProviderPageView", () => {
	it("opens model settings filtered to the provider", async () => {
		const user = userEvent.setup();
		const { router } = renderPage();

		await user.click(
			await screen.findByRole("link", { name: "Model settings" }),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/ai/settings/models"),
		);
		expect(
			new URLSearchParams(router.state.location.search).get("filter"),
		).toBe(`provider:${MockAIProviderOpenAI.name}`);
	});

	it("tests the edited endpoint with the saved key", async () => {
		const testAIProvider = vi
			.spyOn(API, "testAIProvider")
			.mockResolvedValue({ ok: true });
		const user = userEvent.setup();
		renderPage();

		const endpoint = await screen.findByRole("textbox", { name: /endpoint/i });
		await user.clear(endpoint);
		await user.type(endpoint, "https://proxy.example.com/v1");
		await user.click(screen.getByRole("button", { name: "Test connection" }));

		await waitFor(() =>
			expect(testAIProvider).toHaveBeenCalledExactlyOnceWith({
				provider_id: MockAIProviderOpenAI.id,
				type: "openai",
				base_url: "https://proxy.example.com/v1",
				api_keys: [{ id: MockAIProviderOpenAI.api_keys[0].id }],
			}),
		);
	});
});
