import {
	ArrowDownIcon,
	ArrowLeftIcon,
	ArrowRightIcon,
	ArrowUpIcon,
} from "lucide-react";
import { useSyncExternalStore } from "react";
import { Button } from "#/components/Button/Button";
import type {
	TerminalBarKey,
	TerminalModifier,
	TerminalModifiers,
} from "./terminalKeySequences";

/**
 * A modifier toggles a latch; a key is sent. A key with a `glyph` shows it and
 * uses `name` as its accessible name.
 */
type BarButton = Readonly<
	| { modifier: TerminalModifier; name: string }
	| { key: TerminalBarKey; name: string; glyph?: React.ReactNode }
>;

const BAR_BUTTONS: readonly BarButton[] = [
	{ key: "Escape", name: "Esc" },
	{ key: "Tab", name: "Tab" },
	{ modifier: "ctrl", name: "Ctrl" },
	{ modifier: "alt", name: "Alt" },
	{ modifier: "shift", name: "Shift" },
	{
		key: "ArrowLeft",
		name: "Left arrow",
		glyph: <ArrowLeftIcon aria-hidden />,
	},
	{
		key: "ArrowDown",
		name: "Down arrow",
		glyph: <ArrowDownIcon aria-hidden />,
	},
	{ key: "ArrowUp", name: "Up arrow", glyph: <ArrowUpIcon aria-hidden /> },
	{
		key: "ArrowRight",
		name: "Right arrow",
		glyph: <ArrowRightIcon aria-hidden />,
	},
	{ key: "|", name: "Pipe", glyph: "|" },
	{ key: "~", name: "Tilde", glyph: "~" },
	{ key: "/", name: "Slash", glyph: "/" },
	{ key: "-", name: "Dash", glyph: "-" },
];

const subscribeToVisualViewport = (onChange: () => void) => {
	const viewport = window.visualViewport;
	if (!viewport) {
		return () => {};
	}
	viewport.addEventListener("resize", onChange);
	viewport.addEventListener("scroll", onChange);
	return () => {
		viewport.removeEventListener("resize", onChange);
		viewport.removeEventListener("scroll", onChange);
	};
};

// Without `interactive-widget=resizes-content`, the keyboard shrinks only the
// visual viewport, so the covered height is what the visual viewport lost
// below its bottom edge.
const getKeyboardInset = () => {
	const viewport = window.visualViewport;
	if (!viewport) {
		return 0;
	}
	const inset = window.innerHeight - viewport.height - viewport.offsetTop;
	return Math.max(0, Math.round(inset));
};

type TerminalKeyButtonProps = Omit<
	React.ComponentProps<typeof Button>,
	"size" | "className" | "onMouseDown"
>;

const TerminalKeyButton: React.FC<TerminalKeyButtonProps> = ({
	variant = "outline",
	...props
}) => {
	return (
		<Button
			{...props}
			variant={variant}
			size="xs"
			className="h-9 min-w-10 px-2.5 font-mono text-sm"
			// Keeps focus, and with it the phone keyboard, on the terminal's
			// textarea.
			onMouseDown={(event) => event.preventDefault()}
		/>
	);
};

type TerminalKeyBarProps = {
	modifiers: TerminalModifiers;
	onToggleModifier: (modifier: TerminalModifier) => void;
	onKey: (key: TerminalBarKey) => void;
};

/**
 * On-screen key bar for touch devices. It sends keys a phone keyboard lacks,
 * such as Esc, Tab, arrows and latched Ctrl, Alt and Shift, and pads itself
 * by the height the phone keyboard covers so it stays above the keyboard.
 */
export const TerminalKeyBar: React.FC<TerminalKeyBarProps> = ({
	modifiers,
	onToggleModifier,
	onKey,
}) => {
	const keyboardInset = useSyncExternalStore(
		subscribeToVisualViewport,
		getKeyboardInset,
	);

	return (
		<div
			className="shrink-0 border-t bg-surface-secondary"
			style={{ paddingBottom: keyboardInset }}
		>
			<div
				role="group"
				aria-label="Terminal keys"
				className="flex gap-1.5 overflow-x-auto p-1.5"
			>
				{BAR_BUTTONS.map((button) => {
					if ("modifier" in button) {
						const { modifier, name } = button;
						return (
							<TerminalKeyButton
								key={modifier}
								variant={modifiers[modifier] ? "default" : "outline"}
								aria-pressed={modifiers[modifier]}
								onClick={() => onToggleModifier(modifier)}
							>
								{name}
							</TerminalKeyButton>
						);
					}
					const { key, name, glyph } = button;
					return (
						<TerminalKeyButton
							key={key}
							aria-label={glyph ? name : undefined}
							onClick={() => onKey(key)}
						>
							{glyph ?? name}
						</TerminalKeyButton>
					);
				})}
			</div>
		</div>
	);
};
