import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Table, TableBody } from "#/components/Table/Table";
import { MockBuildInfo, MockProvisioner } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { ProvisionerRow } from "./ProvisionerRow";

describe("ProvisionerRow", () => {
	it("expands and collapses provisioner details when toggled", async () => {
		const user = userEvent.setup();
		render(
			<Table>
				<TableBody>
					<ProvisionerRow
						provisioner={MockProvisioner}
						buildVersion={MockBuildInfo.version}
						defaultIsOpen={false}
					/>
				</TableBody>
			</Table>,
		);

		expect(screen.queryByText(MockProvisioner.created_at)).toBeNull();

		await user.click(screen.getByRole("button", { name: /show more/i }));
		expect(screen.getByText(MockProvisioner.created_at)).toHaveTextContent(
			MockProvisioner.created_at,
		);

		await user.click(screen.getByRole("button", { name: /hide/i }));
		expect(screen.queryByText(MockProvisioner.created_at)).toBeNull();
		expect(
			screen.getByRole("button", { name: /show more/i }),
		).toHaveAccessibleName(/show more/i);
	});
});
