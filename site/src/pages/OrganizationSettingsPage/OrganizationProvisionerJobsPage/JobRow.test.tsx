import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Table, TableBody } from "#/components/Table/Table";
import { MockProvisionerJob } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { JobRow } from "./JobRow";

describe("JobRow", () => {
	it("expands and collapses job details when toggled", async () => {
		const user = userEvent.setup();
		render(
			<Table>
				<TableBody>
					<JobRow job={MockProvisionerJob} defaultIsOpen={false} />
				</TableBody>
			</Table>,
		);

		expect(screen.queryByText(MockProvisionerJob.id)).toBeNull();

		await user.click(screen.getByRole("button", { name: /show more/i }));
		expect(screen.getByText(MockProvisionerJob.id)).toHaveTextContent(
			MockProvisionerJob.id,
		);

		await user.click(screen.getByRole("button", { name: /hide/i }));
		expect(screen.queryByText(MockProvisionerJob.id)).toBeNull();
		expect(
			screen.getByRole("button", { name: /show more/i }),
		).toHaveAccessibleName(/show more/i);
	});
});
