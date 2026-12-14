import { screen } from "@testing-library/react";
import { API } from "#/api/api";
import { MockWorkspace } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { ChangeWorkspaceVersionDialog } from "./ChangeWorkspaceVersionDialog";

describe("ChangeWorkspaceVersionDialog", () => {
	it("focuses the version picker while the versions load", async () => {
		vi.spyOn(API, "getTemplateVersions").mockReturnValue(new Promise(() => {}));
		render(
			<ChangeWorkspaceVersionDialog
				open
				workspace={MockWorkspace}
				onClose={vi.fn()}
				onConfirm={vi.fn()}
			/>,
		);

		expect(
			await screen.findByRole("button", { name: "Template version" }),
		).toHaveFocus();
	});
});
