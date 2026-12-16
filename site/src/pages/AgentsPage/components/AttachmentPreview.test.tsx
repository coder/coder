import "#/testHelpers/stories";
import { composeStories } from "@storybook/react-vite";
import { render, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as stories from "./AttachmentPreview.stories";

const { SingleImage, TextAttachment } = composeStories(stories);

const TINY_PNG =
	"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

describe("AttachmentPreview", () => {
	it("previews an image when its thumbnail is clicked", async () => {
		await SingleImage.load();
		const { container: canvasElement } = render(<SingleImage />);
		const args = SingleImage.args;

		const canvas = within(canvasElement);
		await canvas.findByRole("img", { name: "photo.png" });
		await userEvent.click(canvas.getByRole("button", { name: "photo.png" }));
		expect(args.onPreview).toHaveBeenCalledWith(TINY_PNG);
	});

	it("previews a text attachment when its card is clicked", async () => {
		await TextAttachment.load();
		const { container: canvasElement } = render(<TextAttachment />);
		const args = TextAttachment.args;

		const canvas = within(canvasElement);
		const textCard = await canvas.findByRole("button", {
			name: "View clipboard.txt",
		});
		await userEvent.click(textCard);
		expect(args.onTextPreview).toHaveBeenCalledWith(
			"This is the pasted text content.\nIt has multiple lines.\nAnd should be displayed in a readable card format.",
			"clipboard.txt",
			"text/plain",
		);
	});
});
