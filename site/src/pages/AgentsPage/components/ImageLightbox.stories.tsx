import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, userEvent } from "storybook/test";
import { ImageLightbox } from "./ImageLightbox";

// Tiny 1x1 colored PNG so the lightbox has something visible to display.
const TINY_PNG =
	"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

/** A log viewer drawn at screenshot size, with text too small to read fitted. */
const screenshot = (width: number, height: number) => {
	const rows = Array.from(
		{ length: Math.floor((height - 48) / 18) },
		(_, row) =>
			`<text x="16" y="${70 + row * 18}">${String(row + 1).padStart(4, "0")}  INFO  coderd: request served  path=/api/v2/chats/${row}  status=200  latency=${(row * 7) % 90}ms</text>`,
	).join("");
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" font-family="monospace" font-size="12" fill="#d4d4d8"><rect width="100%" height="100%" fill="#18181b"/><rect width="100%" height="40" fill="#27272a"/><text x="16" y="25" font-size="14" fill="#fafafa">coderd.log</text>${rows}</svg>`;
	return `data:image/svg+xml,${encodeURIComponent(svg)}`;
};

const meta: Meta<typeof ImageLightbox> = {
	title: "components/ImageLightbox",
	component: ImageLightbox,
	args: {
		onClose: fn(),
	},
	decorators: [
		(Story) => (
			<div className="flex min-h-64 items-center justify-center p-8 text-content-primary">
				<p>Background content behind the lightbox overlay</p>
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof ImageLightbox>;

export const Default: Story = {
	args: {
		src: TINY_PNG,
	},
};

export const Screenshot: Story = {
	args: {
		src: screenshot(1920, 1080),
	},
};

export const FullPageScreenshot: Story = {
	args: {
		src: screenshot(1280, 4000),
	},
};

export const ZoomedIn: Story = {
	args: {
		src: screenshot(1920, 1080),
	},
	// Hovering Zoom out shows a tooltip with its shortcut. Radix keeps the
	// clicked button's own tooltip closed until the pointer leaves it.
	play: async () => {
		await userEvent.click(
			await screen.findByRole("button", { name: "Zoom in" }),
		);
		await userEvent.hover(screen.getByRole("button", { name: "Zoom out" }));
		await screen.findByRole("tooltip");
	},
};
