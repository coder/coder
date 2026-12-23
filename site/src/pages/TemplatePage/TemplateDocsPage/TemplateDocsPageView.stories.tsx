import type { Meta, StoryObj } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import {
	MockTemplateVersionDocument,
	mockApiError,
} from "#/testHelpers/entities";
import { TemplateDocsPageView } from "./TemplateDocsPageView";

const meta = {
	title: "pages/TemplatePage/TemplateDocsPageView",
	component: TemplateDocsPageView,
	args: {
		documents: [],
		readme: `# Windows workspace\n\n${"Setup instructions.\n\n".repeat(3)}## Remote Desktop Access\n\nConnect to Windows.\n\n### Troubleshooting\n\nRestart the workspace.`,
	},
} satisfies Meta<typeof TemplateDocsPageView>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Readme: Story = {};

const mockDocuments = [
	MockTemplateVersionDocument,
	{
		...MockTemplateVersionDocument,
		name: "Troubleshooting.md",
		content: "## Troubleshooting",
	},
];
export const PublishedDocuments: Story = { args: { documents: mockDocuments } };
export const SelectedDocument: Story = {
	args: { documents: mockDocuments },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("link", {
				name: MockTemplateVersionDocument.name,
			}),
		);
	},
};

export const MissingDocument: Story = {
	args: { documents: mockDocuments },
	parameters: {
		reactRouter: reactRouterParameters({
			location: { searchParams: { doc: "missing.md" } },
		}),
	},
};
export const LoadingDocuments: Story = { args: { isLoading: true } };
export const LoadingSelectedDocument: Story = {
	args: { isLoading: true },
	parameters: {
		reactRouter: reactRouterParameters({
			location: { searchParams: { doc: MockTemplateVersionDocument.name } },
		}),
	},
};
export const DocumentsUnavailable: Story = {
	args: {
		error: mockApiError({ message: "Could not load template documents." }),
	},
};

export const HeadingLink: Story = {
	play: ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("link", { name: "Link to Remote Desktop Access" })
			.focus();
	},
};

export const TableOfContents: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Table of contents" }),
		);
	},
};

export const WithoutHeadings: Story = {
	args: { readme: "Plain text without any headings." },
};

export const Empty: Story = {
	args: { readme: "" },
};
