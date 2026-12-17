import "@xterm/xterm/css/xterm.css";
import type { Terminal } from "@xterm/xterm";
import { cn } from "cn";
import {
	useEffect,
	useEffectEvent,
	useId,
	useImperativeHandle,
	useState,
} from "react";
import {
	ContextMenu,
	ContextMenuContent,
	ContextMenuItem,
	ContextMenuTrigger,
} from "#/components/ContextMenu/ContextMenu";
import { toast } from "#/components/Toaster/toast";
import { type UseClipboardResult, useClipboard } from "#/hooks/useClipboard";
import { isMac } from "#/utils/platform";
import type {
	TerminalAppearance,
	TerminalConnection,
	TerminalEvents,
} from "./types";
import { useTerminalConnection } from "./useTerminalConnection";
import { useXterm } from "./useXterm";

export type WorkspaceTerminalHandle = {
	refit: () => void;
};

type WorkspaceTerminalProps = {
	ref?: React.Ref<WorkspaceTerminalHandle>;
	connection: TerminalConnection;
	appearance: TerminalAppearance;
	events: TerminalEvents;
	className?: string;
	autoFocus?: boolean;
	isVisible?: boolean;
	loading?: boolean;
	errorMessage?: string;
	testId?: string;
};

export const WorkspaceTerminal: React.FC<WorkspaceTerminalProps> = ({
	ref,
	connection,
	appearance,
	events,
	className,
	autoFocus = true,
	isVisible = true,
	loading = false,
	errorMessage,
	testId,
}) => {
	const scopeId = useId();
	// One clipboard instance, so Paste on insecure origins can fall back to
	// the text the terminal last copied.
	const clipboard = useClipboard();
	const { wrapperRef, websocketRef, terminal, refit } = useXterm({
		appearance,
		events,
		isVisible,
		copyToClipboard: clipboard.copyToClipboard,
	});

	useImperativeHandle(
		ref,
		() => ({
			refit,
		}),
		[refit],
	);

	useEffect(() => {
		if (!terminal || !isVisible || !autoFocus || loading) {
			return;
		}

		const frame = requestAnimationFrame(() => {
			terminal.focus();
		});

		return () => {
			cancelAnimationFrame(frame);
		};
	}, [terminal, isVisible, autoFocus, loading]);

	useContentReady(terminal, events.onContentReady);
	useTerminalConnection({
		terminal,
		refit,
		websocketRef,
		connection,
		events,
		isVisible,
		loading,
		errorMessage,
	});

	const terminalScopeSelector = `[data-terminal-scope="${scopeId}"]`;

	return (
		<>
			<style>{`
				${terminalScopeSelector} .xterm {
					padding: 4px;
					width: 100%;
					height: 100%;
				}

				${terminalScopeSelector} .xterm-viewport {
					/* This is required to force full-width on the terminal. */
					/* Otherwise there's a small white bar to the right of the scrollbar. */
					width: auto !important;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar {
					width: 8px;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar-track {
					background-color: transparent;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar-thumb {
					min-height: 20px;
					background-color: hsl(var(--surface-scrollbar));
				}
			`}</style>
			<TerminalContextMenu terminal={terminal} clipboard={clipboard}>
				<div
					className={cn(
						"workspace-terminal size-full flex-1 min-h-0 overflow-hidden bg-surface-tertiary",
						className,
					)}
					ref={wrapperRef}
					data-terminal-scope={scopeId}
					data-testid={testId}
				/>
			</TerminalContextMenu>
		</>
	);
};

// Notify after first output paints so consumers can hide connection latency.
const useContentReady = (
	terminal: Terminal | undefined,
	onContentReady: (() => void) | undefined,
) => {
	const handleContentReady = useEffectEvent(() => {
		onContentReady?.();
	});

	useEffect(() => {
		if (!terminal) {
			return;
		}
		let hasParsedOutput = false;
		const writeParsed = terminal.onWriteParsed(() => {
			hasParsedOutput = true;
		});
		// onWriteParsed fires before xterm paints; gate on the next onRender so
		// pixels are present before the terminal is revealed. clear()/refresh
		// fire onRender without a parse and are intentionally ignored.
		const rendered = terminal.onRender(() => {
			if (!hasParsedOutput) {
				return;
			}
			writeParsed.dispose();
			rendered.dispose();
			handleContentReady();
		});
		return () => {
			writeParsed.dispose();
			rendered.dispose();
		};
	}, [terminal]);
};

type TerminalContextMenuProps = {
	terminal: Terminal | undefined;
	clipboard: UseClipboardResult;
	children: React.ReactNode;
};

const TerminalContextMenu: React.FC<TerminalContextMenuProps> = ({
	terminal,
	clipboard,
	children,
}) => {
	const { copyToClipboard, readFromClipboard } = clipboard;
	const [hasSelection, setHasSelection] = useState(false);
	const handleOpenChange = (open: boolean) => {
		if (open) {
			setHasSelection(Boolean(terminal?.hasSelection()));
		}
	};
	const copyTerminalSelection = () => {
		const selection = terminal?.getSelection();
		if (selection) {
			void copyToClipboard(selection);
		}
	};
	const pasteIntoTerminal = async () => {
		if (!terminal) {
			return;
		}
		try {
			const text = await readFromClipboard();
			if (text) {
				terminal.paste(text);
			}
		} catch (error) {
			toast.error("Failed to paste from clipboard");
			console.error(error);
		} finally {
			terminal.focus();
		}
	};

	return (
		<ContextMenu onOpenChange={handleOpenChange}>
			<ContextMenuTrigger asChild disabled={isMac()}>
				{children}
			</ContextMenuTrigger>
			<ContextMenuContent
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					terminal?.focus();
				}}
			>
				<ContextMenuItem
					disabled={!hasSelection}
					onSelect={copyTerminalSelection}
				>
					Copy
				</ContextMenuItem>
				<ContextMenuItem onSelect={() => void pasteIntoTerminal()}>
					Paste
				</ContextMenuItem>
			</ContextMenuContent>
		</ContextMenu>
	);
};
