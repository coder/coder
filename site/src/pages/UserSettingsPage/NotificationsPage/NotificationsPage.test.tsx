import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import {
	MockNotificationMethodsResponse,
	MockSystemNotificationTemplates,
	MockUserOwner,
} from "#/testHelpers/entities";
import { MockFoundationNotificationTemplates } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import NotificationsPage from "./NotificationsPage";

describe("NotificationsPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sends the preferences when Foundation Events is switched off", async () => {
		server.use(
			http.get("/api/v2/experiments", () => HttpResponse.json(["foundations"])),
		);
		vi.spyOn(API, "getUserNotificationPreferences").mockResolvedValue([]);
		vi.spyOn(API, "getSystemNotificationTemplates").mockResolvedValue(
			MockFoundationNotificationTemplates,
		);
		vi.spyOn(API, "getCustomNotificationTemplates").mockResolvedValue([]);
		vi.spyOn(API, "getNotificationDispatchMethods").mockResolvedValue(
			MockNotificationMethodsResponse,
		);
		const putPreferences = vi
			.spyOn(API, "putUserNotificationPreferences")
			.mockResolvedValue([]);
		renderWithAuth(<NotificationsPage />);

		await userEvent
			.setup()
			.click(await screen.findByRole("switch", { name: "Foundation Events" }));

		await waitFor(() =>
			expect(putPreferences).toHaveBeenCalledWith(MockUserOwner.id, {
				template_disabled_map: {
					"test-foundation-build-failed": true,
					"test-foundation-build-lost-provisioner": true,
				},
			}),
		);
	});

	it("does not list Foundation Events with the foundations experiment off", async () => {
		server.use(http.get("/api/v2/experiments", () => HttpResponse.json([])));
		vi.spyOn(API, "getUserNotificationPreferences").mockResolvedValue([]);
		vi.spyOn(API, "getSystemNotificationTemplates").mockResolvedValue([
			...MockSystemNotificationTemplates,
			...MockFoundationNotificationTemplates,
		]);
		vi.spyOn(API, "getCustomNotificationTemplates").mockResolvedValue([]);
		vi.spyOn(API, "getNotificationDispatchMethods").mockResolvedValue(
			MockNotificationMethodsResponse,
		);
		renderWithAuth(<NotificationsPage />);

		await screen.findByRole("switch", { name: "Workspace Events" });
		expect(
			screen.queryByRole("switch", { name: "Foundation Events" }),
		).not.toBeInTheDocument();
	});
});
