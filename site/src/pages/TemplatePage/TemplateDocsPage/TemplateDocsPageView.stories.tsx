import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

const meta = {
	title: "pages/TemplatePage/TemplateDocsPageView",
	component: TemplateDocsPageView,
	args: {
		readme: `# Windows workspace\n\n${"Setup instructions.\n\n".repeat(3)}## Remote Desktop Access\n\nConnect to Windows.\n\n### Troubleshooting\n\nRestart the workspace.`,
	},
} satisfies Meta<typeof TemplateDocsPageView>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Readme: Story = {};

export const HeadingLink: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("heading", {
				name: /Remote Desktop Access/,
			}),
		);
	},
};

export const TableOfContents: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Table of contents" }),
		);
	},
};

export const TableOfContentsWithoutHeadings: Story = {
	args: { readme: "Plain text without any headings." },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Table of contents" }),
		);
	},
};

export const Empty: Story = {
	args: { readme: "" },
};
