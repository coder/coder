import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { maxAIBudgetDollars } from "#/modules/groups";
import { MockGroup } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import GroupSettingsPageView from "./GroupSettingsPageView";

describe("GroupSettingsPageView", () => {
	it("blocks saving when the AI budget exceeds the maximum", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();

		renderComponent(
			<GroupSettingsPageView
				onSubmit={onSubmit}
				group={MockGroup}
				showAISettings={true}
				initialBudgetDollars={null}
				formErrors={undefined}
				isUpdating={false}
			/>,
		);

		const input = screen.getByLabelText("Monthly limit per member");
		await user.type(input, String(maxAIBudgetDollars + 1));
		await user.tab();

		await waitFor(() => expect(input).toHaveAttribute("aria-invalid", "true"));

		await user.click(screen.getByRole("button", { name: "Save" }));
		expect(onSubmit).not.toHaveBeenCalled();
	});
});
