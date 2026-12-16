import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { getErrorMessage } from "#/api/errors";
import {
	preferenceSettings,
	updatePreferenceSettings,
} from "#/api/queries/users";
import { toast } from "#/components/Toaster/toast";
import {
	CHAT_OVERVIEW_CLEAR_MIN_WIDTH_REM,
	CHAT_OVERVIEW_DOCKED_MIN_WIDTH_REM,
	getPointerDownCard,
} from "../components/ChatOverviewCardShell";
import type { ChatOverviewToggleProps } from "../components/ChatTopBar";
import { useEmbedContext } from "../components/EmbedContext";
import { useChatFullWidth } from "./useChatFullWidth";

const FALLBACK_ROOT_FONT_SIZE_PX = 16;

/**
 * What the chat column's width leaves a docked card: no room, room once the
 * transcript moves aside, or room beside the centered transcript.
 */
type DockRoom = "none" | "reserved" | "clear";

const measureDockRoom = (chatColumn: HTMLElement): DockRoom => {
	const rootFontSize = Number.parseFloat(
		getComputedStyle(document.documentElement).fontSize,
	);
	const widthRem =
		chatColumn.clientWidth /
		(Number.isFinite(rootFontSize) ? rootFontSize : FALLBACK_ROOT_FONT_SIZE_PX);
	if (widthRem < CHAT_OVERVIEW_DOCKED_MIN_WIDTH_REM) {
		return "none";
	}
	return widthRem < CHAT_OVERVIEW_CLEAR_MIN_WIDTH_REM ? "reserved" : "clear";
};

type ChatOverviewLayout = {
	/**
	 * Ref for the chat column, whose width decides where the card goes. The
	 * column excludes the right panel, so an open panel leaves it less room.
	 */
	chatColumnRef: React.RefCallback<HTMLElement>;
	overviewCardRef: React.RefObject<HTMLElement | null>;
	overviewCardId: string;
	/** Undefined in an embedded chat. */
	overviewToggle: ChatOverviewToggleProps | undefined;
	isOverviewCardShown: boolean;
	/** The shown card sits beside the transcript. */
	isOverviewCardDocked: boolean;
	/**
	 * The docked card would cover the centered transcript, so the transcript
	 * and composer must leave it room with `chatOverviewReserveClassName`.
	 */
	isOverviewReserveNeeded: boolean;
	/** Hides a card that covers the transcript. A docked card stays. */
	closeOverviewOverlay: () => void;
};

/**
 * A chat with room docks the card beside the transcript, open or closed by
 * the saved preference. Elsewhere the card covers the transcript: it starts
 * closed, opens on request, and its state is never saved.
 */
export function useChatOverview(): ChatOverviewLayout {
	const cardId = useId();
	const cardRef = useRef<HTMLElement>(null);
	const toggleRef = useRef<HTMLButtonElement>(null);
	const { isEmbedded } = useEmbedContext();
	const [chatFullWidth] = useChatFullWidth();

	const [dockRoom, setDockRoom] = useState<DockRoom>("clear");
	const chatColumnRef = (chatColumn: HTMLElement | null) => {
		if (!chatColumn) {
			return;
		}
		const measure = () => setDockRoom(measureDockRoom(chatColumn));
		// Measure now, not on the observer's first report, so a narrow chat
		// never paints a docked card.
		measure();
		const observer = new ResizeObserver(measure);
		observer.observe(chatColumn);
		return () => observer.disconnect();
	};
	const isOverlay = chatFullWidth || dockRoom === "none";

	const queryClient = useQueryClient();
	// An embedded chat has no overview, and its route skeleton renders
	// before it has a session to read the preference with.
	const preferencesQuery = useQuery({
		...preferenceSettings(),
		enabled: !isEmbedded,
	});
	const savePreference = useMutation({
		...updatePreferenceSettings(queryClient),
		// Saves run one at a time, so the server keeps the last press.
		scope: { id: "agent-chat-overview-open" },
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Failed to save your overview preference."),
			);
		},
	});
	// Closed while the preference loads, so a card the user closed does not
	// flash. A failed load falls back to the server's default, open.
	const isSavedOpen =
		!preferencesQuery.isLoading &&
		(preferencesQuery.data?.agent_chat_overview_open ?? true);
	// The mutation stays pending until the preferences refetch, so the
	// requested value covers the gap and a failed save falls back to the
	// stored one.
	const isDockedOpen =
		(savePreference.isPending
			? savePreference.variables.agent_chat_overview_open
			: undefined) ?? isSavedOpen;

	const [isOverlayOpen, setIsOverlayOpen] = useState(false);
	const [wasOverlay, setWasOverlay] = useState(isOverlay);
	if (wasOverlay !== isOverlay) {
		setWasOverlay(isOverlay);
		setIsOverlayOpen(false);
	}

	const isCardShown = !isEmbedded && (isOverlay ? isOverlayOpen : isDockedOpen);
	const isOverlayCardShown = isCardShown && isOverlay;

	useEffect(() => {
		if (!isOverlayCardShown) {
			return;
		}
		const handleKeyDown = (event: KeyboardEvent) => {
			// A menu, dialog, or tooltip that closes on this key press has
			// already marked it handled.
			if (event.key !== "Escape" || event.defaultPrevented) {
				return;
			}
			if (cardRef.current?.contains(document.activeElement)) {
				toggleRef.current?.focus();
			}
			setIsOverlayOpen(false);
		};
		const handlePointerDown = (event: PointerEvent) => {
			if (
				event.target instanceof Node &&
				getPointerDownCard(event) !== cardRef.current &&
				!toggleRef.current?.contains(event.target)
			) {
				setIsOverlayOpen(false);
			}
		};
		document.addEventListener("keydown", handleKeyDown);
		document.addEventListener("pointerdown", handlePointerDown);
		return () => {
			document.removeEventListener("keydown", handleKeyDown);
			document.removeEventListener("pointerdown", handlePointerDown);
		};
	}, [isOverlayCardShown]);

	return {
		chatColumnRef,
		overviewCardRef: cardRef,
		overviewCardId: cardId,
		overviewToggle: isEmbedded
			? undefined
			: {
					isOpen: isCardShown,
					cardId,
					buttonRef: toggleRef,
					onToggle: () => {
						if (isOverlay) {
							setIsOverlayOpen(!isOverlayOpen);
							return;
						}
						savePreference.mutate({
							agent_chat_overview_open: !isDockedOpen,
						});
					},
				},
		isOverviewCardShown: isCardShown,
		isOverviewCardDocked: isCardShown && !isOverlay,
		isOverviewReserveNeeded:
			isCardShown && !isOverlay && dockRoom === "reserved",
		closeOverviewOverlay: () => setIsOverlayOpen(false),
	};
}
