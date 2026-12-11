import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AssignableRoles } from "#/api/typesGenerated";
import { render } from "#/testHelpers/renderHelpers";
import { CreateEditRolePageView } from "./CreateEditRolePageView";

describe("CreateEditRolePageView", () => {
	it("toggles advanced permissions visibility with the switch", async () => {
		const user = userEvent.setup();
		const role: AssignableRoles | undefined = undefined;
		render(
			<CreateEditRolePageView
				role={role}
				onSubmit={vi.fn()}
				error={undefined}
				isLoading={false}
				organizationName="my-org"
			/>,
		);

		expect(screen.queryByRole("checkbox", { name: "api_key" })).toBeNull();

		const showSwitch = screen.getByRole("switch", {
			name: "Show advanced permissions",
		});
		expect(showSwitch).not.toBeChecked();
		await user.click(showSwitch);

		const hideSwitch = screen.getByRole("switch", {
			name: "Hide advanced permissions",
		});
		expect(hideSwitch).toBeChecked();
		expect(screen.getByRole("checkbox", { name: "api_key" })).not.toBeChecked();

		await user.click(hideSwitch);

		expect(
			screen.getByRole("switch", { name: "Show advanced permissions" }),
		).not.toBeChecked();
		expect(screen.queryByRole("checkbox", { name: "api_key" })).toBeNull();
	});
});
