import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { MockOAuth2ProviderApps } from "#/testHelpers/entities";
import { render, renderWithRouter } from "#/testHelpers/renderHelpers";
import OAuth2AppsSettingsPageView from "./OAuth2AppsSettingsPageView";

const createSettingsTab = (
	overrides: Partial<
		NonNullable<
			React.ComponentProps<typeof OAuth2AppsSettingsPageView>["settings"]
		>
	> = {},
) => ({
	canEdit: true,
	isLoading: false,
	isUpdating: false,
	loadError: undefined,
	updateError: undefined,
	onRetry: vi.fn(),
	dynamicClientRegistrationEnabled: false,
	onDynamicClientRegistrationChange: vi.fn(),
	...overrides,
});

describe("OAuth2AppsSettingsPageView", () => {
	it("scopes settings loadError to the Settings tab and invokes onRetry", async () => {
		const user = userEvent.setup();
		const onRetry = vi.fn();

		render(
			<OAuth2AppsSettingsPageView
				apps={[]}
				isLoadingApps={false}
				appsError={undefined}
				canCreateApp={true}
				settings={createSettingsTab({
					loadError: "settings boom",
					dynamicClientRegistrationEnabled: undefined,
					onRetry,
				})}
			/>,
		);

		expect(
			screen.getByText("No OAuth2 applications configured"),
		).toHaveTextContent("No OAuth2 applications configured");
		expect(screen.queryByText("settings boom")).toBeNull();

		await user.click(screen.getByRole("tab", { name: "Settings" }));
		expect(screen.getByRole("alert")).toHaveTextContent("settings boom");
		expect(screen.queryByRole("button", { name: "Enable" })).toBeNull();
		expect(screen.queryByText(/did not return a value/)).toBeNull();

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(onRetry).toHaveBeenCalledTimes(1);
	});

	it("prioritizes updateError over a stale loadError while keeping the setting control interactive", async () => {
		const user = userEvent.setup();

		render(
			<OAuth2AppsSettingsPageView
				apps={MockOAuth2ProviderApps}
				isLoadingApps={false}
				appsError={undefined}
				canCreateApp={true}
				settings={createSettingsTab({
					loadError: "stale refetch failure",
					updateError: "forbidden: your role changed",
				})}
			/>,
		);

		await user.click(screen.getByRole("tab", { name: "Settings" }));
		expect(screen.getByRole("alert")).toHaveTextContent(
			"forbidden: your role changed",
		);
		expect(screen.queryByText("stale refetch failure")).toBeNull();
		expect(screen.getByRole("button", { name: "Enable" })).toBeEnabled();
	});

	it("falls back to the Applications tab when ?tab=settings is requested without settings permission", () => {
		const router = createMemoryRouter(
			[
				{
					path: "/",
					element: (
						<OAuth2AppsSettingsPageView
							apps={MockOAuth2ProviderApps}
							isLoadingApps={false}
							appsError={undefined}
							canCreateApp={true}
							settings={undefined}
						/>
					),
				},
			],
			{ initialEntries: ["/?tab=settings"] },
		);

		renderWithRouter(router);

		expect(screen.getByRole("tab", { name: "Applications" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		expect(screen.queryByRole("tab", { name: "Settings" })).toBeNull();
		expect(screen.queryByRole("button", { name: "Enable" })).toBeNull();
	});
});
