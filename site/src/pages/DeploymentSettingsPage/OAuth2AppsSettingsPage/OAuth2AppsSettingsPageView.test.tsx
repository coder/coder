import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { MockOAuth2ProviderApps } from "#/testHelpers/entities";
import { render, renderWithRouter } from "#/testHelpers/renderHelpers";
import * as stories from "./OAuth2AppsSettingsPageView.stories";

const {
	SettingsFetchErrorKeepsAppsEmptyState,
	SettingsUpdateErrorKeepsSettingVisible,
	SettingsTabHiddenWithoutPermission,
} = composeStories(stories);

describe("OAuth2AppsSettingsPageView", () => {
	it("retries failed settings and still lets the admin add an application from the empty list", async () => {
		const user = userEvent.setup();
		const onRetry = vi.fn();
		const settings = SettingsFetchErrorKeepsAppsEmptyState.args.settings;
		if (!settings) throw new Error("Expected a failed settings request");

		const router = createMemoryRouter([
			{
				path: "/",
				element: (
					<SettingsFetchErrorKeepsAppsEmptyState
						settings={{ ...settings, onRetry }}
					/>
				),
			},
			{ path: "/deployment/oauth2-provider/apps/add", element: null },
		]);
		renderWithRouter(router);

		await user.click(screen.getByRole("tab", { name: "Settings" }));
		const panel = await screen.findByRole("tabpanel", { name: "Settings" });
		await user.click(within(panel).getByRole("button", { name: "Retry" }));
		expect(onRetry).toHaveBeenCalledTimes(1);

		await user.click(screen.getByRole("tab", { name: "Applications" }));
		const apps = await screen.findByRole("tabpanel", { name: "Applications" });
		await user.click(
			within(apps).getByRole("link", { name: "Add application" }),
		);
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				"/deployment/oauth2-provider/apps/add",
			),
		);
	});

	it("announces the update failure over a stale load error and lets the admin retry the change", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const settings = SettingsUpdateErrorKeepsSettingVisible.args.settings;
		if (!settings) throw new Error("Expected a failed settings update");

		render(
			<SettingsUpdateErrorKeepsSettingVisible
				settings={{
					...settings,
					loadError: "stale refetch failure",
					updateError: "forbidden: your role changed",
					onDynamicClientRegistrationChange: onChange,
				}}
			/>,
		);

		await user.click(screen.getByRole("tab", { name: "Settings" }));
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"forbidden: your role changed",
		);
		await user.click(screen.getByRole("button", { name: "Enable" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Enable" }));
		expect(onChange).toHaveBeenCalledExactlyOnceWith(true);
	});

	it("opens an application from the fallback tab when the settings deep link is not permitted", async () => {
		const user = userEvent.setup();
		const router = createMemoryRouter(
			[
				{
					path: "/",
					element: (
						<SettingsTabHiddenWithoutPermission
							apps={MockOAuth2ProviderApps}
							isLoadingApps={false}
						/>
					),
				},
				{ path: "/deployment/oauth2-provider/apps/:id", element: null },
			],
			{ initialEntries: ["/?tab=settings"] },
		);

		renderWithRouter(router);
		const app = MockOAuth2ProviderApps[0];
		const panel = screen.getByRole("tabpanel", { name: "Applications" });
		await user.click(
			within(panel).getByRole("button", {
				name: (name) => name.includes(app.name),
			}),
		);
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/deployment/oauth2-provider/apps/${app.id}`,
			),
		);
	});
});
