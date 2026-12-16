import { screen, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import type { Permissions } from "#/modules/permissions";
import {
	MockNoPermissions,
	MockOAuth2ProviderApps,
	MockOAuth2ProviderSettings,
	MockUserOwner,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import OAuth2AppsSettingsPage from "./OAuth2AppsSettingsPage";

let mockPermissions: Permissions = { ...MockNoPermissions };

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: mockPermissions,
	}),
}));

describe("OAuth2AppsSettingsPage", () => {
	beforeEach(() => {
		mockPermissions = { ...MockNoPermissions };
		vi.spyOn(API, "getOAuth2ProviderApps").mockResolvedValue(
			MockOAuth2ProviderApps,
		);
	});

	it("hides the Settings tab and skips fetching settings without viewDeploymentConfig even when editDeploymentConfig is granted", async () => {
		mockPermissions = {
			...MockNoPermissions,
			createOAuth2App: true,
			viewDeploymentConfig: false,
			editDeploymentConfig: true,
		};
		const getSettings = vi
			.spyOn(API, "getOAuth2ProviderSettings")
			.mockResolvedValue(MockOAuth2ProviderSettings);

		render(<OAuth2AppsSettingsPage />);

		await waitFor(() => {
			expect(screen.getByRole("tab", { name: "Applications" })).toHaveAttribute(
				"aria-selected",
				"true",
			);
		});
		expect(screen.queryByRole("tab", { name: "Settings" })).toBeNull();
		expect(screen.queryByRole("button", { name: "Enable" })).toBeNull();
		expect(getSettings).not.toHaveBeenCalled();
	});
});
