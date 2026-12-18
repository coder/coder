import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./AttachmentPreview.stories";

const { SingleImage } = composeStories(stories);

describe("AttachmentPreview", () => {
	it("calls onPreview with the preview URL when an image thumbnail is clicked", async () => {
		const user = userEvent.setup();
		const onPreview = vi.fn();
		render(<SingleImage onPreview={onPreview} />);

		await user.click(screen.getByRole("button", { name: "photo.png" }));
		expect(onPreview).toHaveBeenCalledExactlyOnceWith(
			SingleImage.args.previewUrls?.values().next().value,
		);
	});
});
