import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import type { CreateAIGatewayKeyResponse } from "#/api/typesGenerated";
import { MockCreateAIGatewayKeyResponse } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./CreateGatewayKeyDialog.stories";

const { Form } = composeStories(stories);

const DialogHarness: React.FC<{
	onCreate: (name: string) => void;
	onClose: () => void;
}> = ({ onCreate, onClose }) => {
	const [open, setOpen] = useState(true);
	const [createdKey, setCreatedKey] = useState<
		CreateAIGatewayKeyResponse | undefined
	>(undefined);

	return (
		<div>
			<button type="button" onClick={() => setOpen(true)}>
				Open dialog
			</button>
			<Form
				open={open}
				createdKey={createdKey}
				onCreate={(name) => {
					onCreate(name);
					setCreatedKey(MockCreateAIGatewayKeyResponse);
				}}
				onClose={() => {
					onClose();
					setCreatedKey(undefined);
					setOpen(false);
				}}
			/>
		</div>
	);
};

describe("CreateGatewayKeyDialog", () => {
	it("submits key name, closes on Done, and resets form when reopened", async () => {
		const user = userEvent.setup();
		const onCreate = vi.fn();
		const onClose = vi.fn();

		render(<DialogHarness onCreate={onCreate} onClose={onClose} />);

		await user.type(await screen.findByLabelText("Name"), "new-gateway");
		await user.click(screen.getByRole("button", { name: "Create" }));

		await waitFor(() => {
			expect(onCreate).toHaveBeenCalledWith("new-gateway");
		});
		await user.click(await screen.findByRole("button", { name: "Done" }));
		expect(onClose).toHaveBeenCalledTimes(1);

		await user.click(screen.getByRole("button", { name: "Open dialog" }));

		await user.type(await screen.findByLabelText("Name"), "second-gateway");
		await user.click(screen.getByRole("button", { name: "Create" }));
		await waitFor(() =>
			expect(onCreate).toHaveBeenNthCalledWith(2, "second-gateway"),
		);
	});
});
