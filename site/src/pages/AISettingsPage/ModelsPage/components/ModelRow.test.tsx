import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { Table, TableBody } from "#/components/Table/Table";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { mockClaude } from "../testFixtures";
import { ModelRow } from "./ModelRow";

const providerTypeByID = new Map<string, string>([
	["prov-openai", "openai"],
	["prov-anthropic", "anthropic"],
]);

describe("ModelRow", () => {
	it("focuses the Unavailable badge tooltip and does not invoke row onClick on Enter", async () => {
		const user = userEvent.setup();
		const onClick = vi.fn();

		renderComponent(
			<Table>
				<TableBody>
					<ModelRow
						model={{ ...mockClaude, enabled: true }}
						providerLabel=""
						providerTypeByID={providerTypeByID}
						hasProvider={false}
						providerEnabled={false}
						onClick={onClick}
					/>
				</TableBody>
			</Table>,
		);

		const notice = screen.getByRole("button", { name: "Unavailable" });
		notice.focus();
		expect(notice).toHaveFocus();
		const tooltip = await screen.findByRole("tooltip");
		expect(tooltip).toHaveTextContent(
			"The provider connected to this model has been deleted.",
		);

		await user.keyboard("{Enter}");
		expect(onClick).not.toHaveBeenCalled();
	});
});
