import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMockFile } from "#/testHelpers/files";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { AttachmentPreview } from "./AttachmentPreview";

it("opens each draft preview with its content and navigation trigger", async () => {
	const user = userEvent.setup();
	const image = createMockFile("photo.png", "image/png");
	const text = createMockFile("clipboard.txt", "text/plain");
	const onPreview = vi.fn();
	const onTextPreview = vi.fn();
	renderComponent(
		<AttachmentPreview
			attachments={[image, text]}
			previewUrls={new Map([[image, "blob:photo"]])}
			textContents={new Map([[text, "First line\nSecond line"]])}
			onPreview={onPreview}
			onTextPreview={onTextPreview}
			onRemove={vi.fn()}
			onInlineText={vi.fn()}
		/>,
	);
	const photo = screen.getByRole("button", { name: "photo.png" });
	await user.click(photo);
	expect(onPreview).toHaveBeenCalledWith("blob:photo", photo);
	const clipboard = screen.getByRole("button", { name: "View clipboard.txt" });
	await user.click(clipboard);
	expect(onTextPreview).toHaveBeenCalledWith(
		"First line\nSecond line",
		text.name,
		text.type,
		clipboard,
	);
});
