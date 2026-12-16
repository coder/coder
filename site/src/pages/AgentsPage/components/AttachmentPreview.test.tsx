import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./AttachmentPreview.stories";

const { SingleImage } = composeStories(stories);

const TINY_PNG =
	"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

describe("AttachmentPreview", () => {
	it("calls onPreview with the preview URL when an image thumbnail is clicked", async () => {
		const user = userEvent.setup();
		const onPreview = vi.fn();
		render(<SingleImage onPreview={onPreview} />);

		await user.click(screen.getByRole("button", { name: "photo.png" }));
		expect(onPreview).toHaveBeenCalledWith(TINY_PNG);
	});
});
