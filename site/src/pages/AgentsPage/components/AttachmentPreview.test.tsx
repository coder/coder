import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { createMockFile } from "#/testHelpers/files";
import { AttachmentPreview, type UploadState } from "./AttachmentPreview";

const TINY_PNG =
	"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

describe("AttachmentPreview", () => {
	it("calls onPreview with the preview URL when an image thumbnail is clicked", async () => {
		const user = userEvent.setup();
		const onPreview = vi.fn();
		const file = createMockFile("photo.png", "image/png");

		render(
			<AttachmentPreview
				attachments={[file]}
				uploadStates={
					new Map<File, UploadState>([
						[file, { status: "uploaded", fileId: "file-1" }],
					])
				}
				previewUrls={new Map<File, string>([[file, TINY_PNG]])}
				onRemove={vi.fn()}
				onPreview={onPreview}
				onTextPreview={vi.fn()}
				onInlineText={vi.fn()}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "photo.png" }));
		expect(onPreview).toHaveBeenCalledWith(TINY_PNG);
	});
});
