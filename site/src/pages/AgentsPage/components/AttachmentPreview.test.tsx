import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { describe, expect, it, vi } from "vitest";
import { createMockFile } from "#/testHelpers/files";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { AttachmentPreview } from "./AttachmentPreview";

describe("AttachmentPreview", () => {
	it("keeps keyboard focus on a draft when its preview expires", async () => {
		const user = userEvent.setup();
		const file = createMockFile("notes.txt", "text/plain");
		server.use(
			http.get(
				"/api/v2/chats/files/notes",
				() => new HttpResponse(null, { status: 404 }),
			),
		);
		renderComponent(
			<AttachmentPreview
				attachments={[file]}
				uploadStates={
					new Map([[file, { status: "uploaded", fileId: "notes" }]])
				}
				onPreview={vi.fn()}
				onTextPreview={vi.fn()}
				onRemove={vi.fn()}
				onInlineText={vi.fn()}
			/>,
		);
		await user.tab();
		await user.keyboard("{Enter}");
		expect(
			await screen.findByRole("button", { name: "notes.txt expired" }),
		).toHaveFocus();
		await user.tab();
		expect(
			screen.getByRole("button", { name: "Remove notes.txt" }),
		).toHaveFocus();
	});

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
		const clipboard = screen.getByRole("button", {
			name: "View clipboard.txt",
		});
		await user.click(clipboard);
		expect(onTextPreview).toHaveBeenCalledWith(
			"First line\nSecond line",
			text.name,
			text.type,
			clipboard,
		);
	});
});
