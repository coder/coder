import { screen, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import {
	MockNoPermissions,
	MockOAuth2ProviderApps,
	MockOAuth2ProviderSettings,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import OAuth2AppsSettingsPage from "./OAuth2AppsSettingsPage";

describe("OAuth2AppsSettingsPage", () => {
	it.each([
		{ view: false, edit: true, tab: "Applications", requests: 0 },
		{ view: true, edit: false, tab: "Settings", requests: 1 },
	])(
		"gates the settings deep link and request on view=$view, not edit=$edit",
		async ({ view, edit, tab, requests }) => {
			vi.spyOn(API, "checkAuthorization").mockResolvedValue({
				...MockNoPermissions,
				createOAuth2App: true,
				viewDeploymentConfig: view,
				editDeploymentConfig: edit,
			});
			const getApps = vi
				.spyOn(API, "getOAuth2ProviderApps")
				.mockResolvedValue(MockOAuth2ProviderApps);
			const getSettings = vi
				.spyOn(API, "getOAuth2ProviderSettings")
				.mockResolvedValue(MockOAuth2ProviderSettings);

			renderWithAuth(<OAuth2AppsSettingsPage />, { route: "/?tab=settings" });

			await waitFor(() => expect(getApps).toHaveBeenCalled());
			expect(getSettings).toHaveBeenCalledTimes(requests);
			expect(screen.getByRole("tab", { name: tab })).toHaveAttribute(
				"aria-selected",
				"true",
			);
		},
	);
});
