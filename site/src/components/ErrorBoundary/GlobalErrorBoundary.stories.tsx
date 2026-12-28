import type { Meta, StoryObj } from "@storybook/react-vite";
import type { ErrorResponse } from "react-router";
import { expect, userEvent, within } from "storybook/test";
import { GlobalErrorBoundaryInner } from "./GlobalErrorBoundary";

/**
 * React Router ErrorResponses have a "hidden" internal field that RR uses to
 * detect whether something is a loader error. The property doesn't exist in
 * the type information, but it does exist at runtime, and we need it to mock
 * out the story correctly
 */
type FullErrorResponse = Readonly<
	ErrorResponse & {
		internal: true;
	}
>;

const meta = {
	title: "components/GlobalErrorBoundary",
	component: GlobalErrorBoundaryInner,
} satisfies Meta<typeof GlobalErrorBoundaryInner>;

export default meta;
type Story = StoryObj<typeof meta>;

/**
 * A real stack trace has the server's port and hashed file names in it, so
 * every Pixel capture would look different.
 */
const errorWithFixedStack = Object.assign(new Error("Something blew up :("), {
	stack: `Error: Something blew up :(
    at WorkspacePage (https://coder.example.com/assets/WorkspacePage.js:11:2530)
    at renderWithHooks (https://coder.example.com/assets/react.js:1:215)
    at performWork (https://coder.example.com/assets/react.js:11:3268)`,
});

export const VanillaJavascriptError: Story = {
	args: {
		error: errorWithFixedStack,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const showErrorButton = canvas.getByRole("button", {
			name: /Show error/i,
		});
		await userEvent.click(showErrorButton);
	},
};

export const ReactRouterErrorResponse: Story = {
	args: {
		error: {
			internal: true,
			status: 500,
			statusText: "Aww, beans!",
			data: { message: "beans" },
		} satisfies FullErrorResponse,
	},
	play: async ({ canvasElement, args }) => {
		const error = args.error as FullErrorResponse;
		const canvas = within(canvasElement);
		const showErrorButton = canvas.getByRole("button", {
			name: /Show error/i,
		});
		await userEvent.click(showErrorButton);

		// Verify that error message content is now on screen; defer to
		// accessible name queries as much as possible
		const header = canvas.getByRole("heading", { name: /Aww, beans!/i });
		expect(header).toHaveTextContent(String(error.status));

		const codeBlock = canvas.getByTestId("code");
		const content = codeBlock.innerText;
		const parsed = JSON.parse(content);
		expect(parsed).toEqual(error.data);
	},
};

export const UnparsableError: Story = {
	args: {
		error: { thisIsDefinitelyWrong: true },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const showErrorButton = canvas.queryByRole("button", {
			name: /Show error/i,
		});
		expect(showErrorButton).toBe(null);
	},
};
