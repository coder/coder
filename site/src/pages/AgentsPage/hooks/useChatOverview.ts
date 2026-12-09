import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { getErrorMessage } from "#/api/errors";
import {
	preferenceSettings,
	updatePreferenceSettings,
} from "#/api/queries/users";
import { toast } from "#/components/Toaster/toast";
import { CHAT_OVERVIEW_DOCKED_MIN_WIDTH_REM } from "../components/ChatOverviewCardShell";
import type { ChatOverviewToggleProps } from "../components/ChatTopBar";
import { useEmbedContext } from "../components/EmbedContext";
import { useChatFullWidth } from "./useChatFullWidth";

const FALLBACK_ROOT_FONT_SIZE_PX = 16;

type ChatOverviewLayout = {
	/** Ref for the chat container, whose width decides where the card goes. */
	overviewContainerRef: React.RefCallback<HTMLElement>;
	overviewCardRef: React.RefObject<HTMLElement | null>;
	overviewCardId: string;
	/** Undefined in an embedded chat. */
	overviewToggle: ChatOverviewToggleProps | undefined;
	isOverviewCardShown: boolean;
	/** The shown card sits beside the transcript, which leaves room for it. */
	isOverviewCardDocked: boolean;
	/** Hides a card that covers the transcript. A docked card stays. */
	closeOverviewOverlay: () => void;
};

/**
 * A chat with room docks the card beside the transcript, open or closed by
 * the saved preference. Elsewhere the card covers the transcript: it starts
 * closed, opens on request, and its state is never saved.
 */
export function useChatOverview({
	isRightPanelOpen,
}: {
	isRightPanelOpen: boolean;
}): ChatOverviewLayout {
	const cardId = useId();
	const cardRef = useRef<HTMLElement>(null);
	const toggleRef = useRef<HTMLButtonElement>(null);
	const { isEmbedded } = useEmbedContext();
	const [chatFullWidth] = useChatFullWidth();

	const [hasRoomToDock, setHasRoomToDock] = useState(true);
	const containerRef = (container: HTMLElement | null) => {
		if (!container) {
			return;
		}
		const measure = () => {
			const rootFontSize = Number.parseFloat(
				getComputedStyle(document.documentElement).fontSize,
			);
			setHasRoomToDock(
				container.clientWidth >=
					CHAT_OVERVIEW_DOCKED_MIN_WIDTH_REM *
						(Number.isFinite(rootFontSize)
							? rootFontSize
							: FALLBACK_ROOT_FONT_SIZE_PX),
			);
		};
		// Measure now, not on the observer's first report, so a narrow chat
		// never paints a docked card.
		measure();
		const observer = new ResizeObserver(measure);
		observer.observe(container);
		return () => observer.disconnect();
	};
	const isOverlay = isRightPanelOpen || chatFullWidth || !hasRoomToDock;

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
				!cardRef.current?.contains(event.target) &&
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
		overviewContainerRef: containerRef,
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
		closeOverviewOverlay: () => setIsOverlayOpen(false),
	};
}
