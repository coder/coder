import type { StoryContext } from "@storybook/react-vite";
import { userEvent, within } from "storybook/test";

/** Opens a working block by its accessible summary. */
export const expandBlock =
	(name: string | RegExp) =>
	async ({ canvasElement }: Pick<StoryContext, "canvasElement">) => {
		await userEvent.click(within(canvasElement).getByRole("button", { name }));
	};
