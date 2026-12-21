import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, waitFor, within } from "storybook/test";
import { Avatar } from "./Avatar";

const meta: Meta<typeof Avatar> = {
	title: "components/Avatar",
	component: Avatar,
	args: {
		src: "/pwa-icon-192.png",
	},
};

export default meta;
type Story = StoryObj<typeof Avatar>;

export const ImageLgSize: Story = {
	args: { size: "lg" },
};

export const ImageMdSize: Story = {};

export const ImageSmSize: Story = {
	args: { size: "sm" },
};

export const ImageXsSize: Story = {
	args: { size: "xs" },
};

export const IconLgSize: Story = {
	args: {
		size: "lg",
		variant: "icon",
		src: "/icon/code.svg",
	},
};

export const IconMdSize: Story = {
	args: {
		variant: "icon",
		src: "/icon/code.svg",
	},
};

export const IconSmSize: Story = {
	args: {
		variant: "icon",
		size: "sm",
		src: "/icon/code.svg",
	},
};

export const IconXsSize: Story = {
	args: {
		variant: "icon",
		size: "xs",
		src: "/icon/code.svg",
	},
};

export const NonSquaredIcon: Story = {
	args: {
		variant: "icon",
		src: "/icon/docker.png",
	},
};

export const BuiltInEmojiLgSize: Story = {
	args: {
		size: "lg",
		src: "/emojis/1f64c.png",
	},
};

export const BuiltInEmojiMdSize: Story = {
	args: {
		src: "/emojis/1f64c.png",
	},
};

export const BuiltInEmojiSmSize: Story = {
	args: {
		size: "sm",
		src: "/emojis/1f64c.png",
	},
};

export const BuiltInEmojiXsSize: Story = {
	args: {
		size: "xs",
		src: "/emojis/1f64c.png",
	},
};

export const FallbackLgSize: Story = {
	args: {
		src: "",
		size: "lg",
		fallback: "Adriana Rodrigues",
	},
};

export const FallbackMdSize: Story = {
	args: {
		src: "",
		fallback: "Adriana Rodrigues",
	},
};

export const FallbackSmSize: Story = {
	args: {
		src: "",
		size: "sm",
		fallback: "Adriana Rodrigues",
	},
};

export const FallbackXsSize: Story = {
	args: {
		src: "",
		size: "xs",
		fallback: "Adriana Rodrigues",
	},
};

export const UnicodeFallbacks: Story = {
	render: () => (
		<div className="flex flex-wrap gap-4">
			{[
				"A🚀 Research",
				"👩🏽‍💻 Developers",
				"E\u0301lodie",
				"東京",
				"Jo",
				"J",
			].map((fallback) => (
				<Avatar key={fallback} size="lg" fallback={fallback} />
			))}
		</div>
	),
};

export const WithAlt: Story = {
	args: {
		variant: "icon",
		src: "/icon/code.svg",
		alt: "Visual Studio Code template",
	},
	play: async ({ canvasElement }) => {
		await waitFor(async () => {
			const img = await within(canvasElement).findByAltText(
				"Visual Studio Code template",
			);
			expect(img.tagName).toBe("IMG");
		});
	},
};
