import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { UserChatCompactionThreshold } from "#/api/typesGenerated";
import type * as DashboardModule from "#/modules/dashboard/useDashboard";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockCompactionChatModel,
	MockCompactionOrganization,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import { MockUserChatCompactionThresholds } from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AgentSettingsCompactionPage from "./AgentSettingsCompactionPage";

vi.mock("#/modules/dashboard/useDashboard", async (importOriginal) => ({
	...(await importOriginal<typeof DashboardModule>()),
	useDashboard: () => ({ organizations: [MockCompactionOrganization] }),
}));

afterEach(() => {
	vi.restoreAllMocks();
});

it("locks only the pending model on return and refreshes after both writes finish", async () => {
	const user = userEvent.setup();
	const first = createDeferred<UserChatCompactionThreshold>();
	const second = createDeferred<UserChatCompactionThreshold>();
	const api = API.experimental;
	vi.spyOn(api, "getChatModels").mockResolvedValue({
		models: [MockChatModel, MockCompactionChatModel],
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(api, "getOrganizationChatModelOverrides").mockResolvedValue({
		overrides: [],
	});
	const load = vi
		.spyOn(api, "getUserChatCompactionThresholds")
		.mockResolvedValue(MockUserChatCompactionThresholds);
	const save = vi
		.spyOn(api, "updateUserChatCompactionThreshold")
		.mockReturnValueOnce(first.promise)
		.mockReturnValue(second.promise);
	const router = createMemoryRouter(
		[
			{ path: "/", element: <h1>General</h1> },
			{ path: "/compaction", element: <AgentSettingsCompactionPage /> },
		],
		{ initialEntries: ["/", "/compaction"] },
	);
	renderWithRouter(router);

	const increase = async (name: RegExp) => {
		const slider = await screen.findByRole("slider", { name });
		act(() => slider.focus());
		await user.keyboard("{ArrowRight}");
	};
	await increase(/gpt-5/);
	expect(save).toHaveBeenCalledExactlyOnceWith(MockChatModel.id, {
		threshold_percent: 71,
	});
	await act(() => router.navigate(-1));
	await act(() => router.navigate(1));
	await increase(/gpt-5/);
	await increase(/Compact Mini/);
	expect(save).toHaveBeenCalledTimes(2);
	expect(save).toHaveBeenLastCalledWith(MockCompactionChatModel.id, {
		threshold_percent: 51,
	});

	load.mockClear();
	await act(async () => {
		first.resolve({ model_config_id: MockChatModel.id, threshold_percent: 71 });
	});
	expect(load).not.toHaveBeenCalled();
	await act(async () => {
		second.resolve({
			model_config_id: MockCompactionChatModel.id,
			threshold_percent: 51,
		});
	});
	expect(load).toHaveBeenCalledOnce();
});
