import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, spyOn } from "storybook/test";
import { TerminalKeyBar } from "./TerminalKeyBar";
import { NO_MODIFIERS } from "./terminalKeySequences";

const meta: Meta<typeof TerminalKeyBar> = {
	title: "modules/terminal/TerminalKeyBar",
	component: TerminalKeyBar,
	parameters: {
		layout: "fullscreen",
		pixel: { matrix: { viewports: ["phone"] } },
	},
	globals: { viewport: { value: "iphone12" } },
	args: {
		modifiers: NO_MODIFIERS,
		onToggleModifier: fn(),
		onKey: fn(),
	},
	// Stands in for the terminal above the bar, as WorkspaceTerminal lays out.
	decorators: [
		(Story) => (
			<div className="flex h-dvh flex-col">
				<div className="flex-1 bg-surface-tertiary" />
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof TerminalKeyBar>;

export const Idle: Story = {};

export const CtrlLatched: Story = {
	args: {
		modifiers: { ...NO_MODIFIERS, ctrl: true },
	},
};

export const KeyboardOpen: Story = {
	beforeEach: () => {
		const viewport = window.visualViewport;
		if (!viewport) {
			return;
		}
		// The phone keyboard shrinks the visual viewport, not the layout one.
		const height = spyOn(viewport, "height", "get").mockReturnValue(
			window.innerHeight - 300,
		);
		return () => height.mockRestore();
	},
};
