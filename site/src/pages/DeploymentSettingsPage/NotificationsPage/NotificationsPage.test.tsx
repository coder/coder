import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import DeploymentConfigProvider from "#/modules/management/DeploymentConfigProvider";
import {
	MockNotificationMethodsResponse,
	MockSystemNotificationTemplates,
} from "#/testHelpers/entities";
import { MockFoundationNotificationTemplates } from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import NotificationsPage from "./NotificationsPage";

describe("NotificationsPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sets the method of a Foundation Events template with the foundations experiment on", async () => {
		server.use(
			http.get("/api/v2/experiments", () => HttpResponse.json(["foundations"])),
		);
		vi.spyOn(API, "getSystemNotificationTemplates").mockResolvedValue(
			MockFoundationNotificationTemplates,
		);
		vi.spyOn(API, "getCustomNotificationTemplates").mockResolvedValue([]);
		vi.spyOn(API, "getNotificationDispatchMethods").mockResolvedValue(
			MockNotificationMethodsResponse,
		);
		const updateMethod = vi
			.spyOn(API, "updateNotificationTemplateMethod")
			.mockResolvedValue();
		const [template] = MockFoundationNotificationTemplates;
		const user = userEvent.setup();
		renderWithAuth(<DeploymentConfigProvider />, {
			route: "/deployment/notifications",
			path: "/deployment",
			children: [{ path: "notifications", element: <NotificationsPage /> }],
		});

		await user.click(
			await screen.findByRole("combobox", {
				name: `Notification method for ${template.name}`,
			}),
		);
		await user.click(
			within(await screen.findByRole("listbox")).getByRole("option", {
				name: "Webhook",
			}),
		);

		await waitFor(() =>
			expect(updateMethod).toHaveBeenCalledWith(template.id, {
				method: "webhook",
			}),
		);
	});

	it("does not list Foundation Events with the foundations experiment off", async () => {
		server.use(http.get("/api/v2/experiments", () => HttpResponse.json([])));
		vi.spyOn(API, "getSystemNotificationTemplates").mockResolvedValue([
			...MockSystemNotificationTemplates,
			...MockFoundationNotificationTemplates,
		]);
		vi.spyOn(API, "getCustomNotificationTemplates").mockResolvedValue([]);
		vi.spyOn(API, "getNotificationDispatchMethods").mockResolvedValue(
			MockNotificationMethodsResponse,
		);
		const [systemTemplate] = MockSystemNotificationTemplates;
		const [foundationTemplate] = MockFoundationNotificationTemplates;
		renderWithAuth(<DeploymentConfigProvider />, {
			route: "/deployment/notifications",
			path: "/deployment",
			children: [{ path: "notifications", element: <NotificationsPage /> }],
		});

		await screen.findByRole("combobox", {
			name: `Notification method for ${systemTemplate.name}`,
		});
		expect(
			screen.queryByRole("combobox", {
				name: `Notification method for ${foundationTemplate.name}`,
			}),
		).not.toBeInTheDocument();
	});
});
