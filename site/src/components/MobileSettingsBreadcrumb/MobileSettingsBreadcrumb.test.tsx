import { render, screen } from "@testing-library/react";
import { userEvent } from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { MobileSettingsBreadcrumb } from "./MobileSettingsBreadcrumb";

const LocationProbe = () => {
	const location = useLocation();
	return <output aria-label="Current location">{location.pathname}</output>;
};

const renderBreadcrumb = () =>
	render(
		<MemoryRouter initialEntries={["/settings/account"]}>
			<MobileSettingsBreadcrumb
				items={[
					{ label: "Settings" },
					{
						label: "Account",
						current: true,
						menu: [
							{ label: "Account", to: "/settings/account", current: true },
							{ label: "Appearance", to: "/settings/appearance" },
						],
					},
				]}
			/>
			<LocationProbe />
		</MemoryRouter>,
	);

describe("MobileSettingsBreadcrumb", () => {
	it("navigates through the menu with the keyboard", async () => {
		const user = userEvent.setup();
		renderBreadcrumb();

		await user.tab();
		await user.keyboard("{Enter}{ArrowDown}{Enter}");

		expect(
			screen.getByRole("status", { name: "Current location" }).textContent,
		).toBe("/settings/appearance");
	});

	it("closes on Escape and returns focus to the trigger", async () => {
		const user = userEvent.setup();
		renderBreadcrumb();
		const trigger = screen.getByRole("button", { name: "Account" });

		await user.click(trigger);
		await user.keyboard("{ArrowDown}{Escape}");

		expect(trigger).toHaveFocus();
	});
});
