/**
 * Utilities for persisting and restoring chat input drafts.
 *
 * Drafts are stored in localStorage. The current format stores the
 * serialized Lexical editor state JSON so that file-reference and skill chips
 * survive navigation. Legacy drafts (plain-text strings) are detected
 * and handled transparently on read.
 */

import { useSyncExternalStore } from "react";

const draftPresenceListeners = new Set<() => void>();
let isDraftPresenceNotifyScheduled = false;

// Some writers run during render, such as state initializers that prune
// stale attachments, and updating subscribers there is a render-phase update.
const notifyDraftPresenceChanged = () => {
	if (isDraftPresenceNotifyScheduled) {
		return;
	}
	isDraftPresenceNotifyScheduled = true;
	queueMicrotask(() => {
		isDraftPresenceNotifyScheduled = false;
		for (const listener of draftPresenceListeners) {
			listener();
		}
	});
};

const handleDraftStorageEvent = (event: StorageEvent) => {
	if (
		event.key === null ||
		(event.oldValue === null) !== (event.newValue === null)
	) {
		notifyDraftPresenceChanged();
	}
};

const subscribeToDraftPresence = (listener: () => void) => {
	if (draftPresenceListeners.size === 0) {
		window.addEventListener("storage", handleDraftStorageEvent);
	}
	draftPresenceListeners.add(listener);
	return () => {
		draftPresenceListeners.delete(listener);
		if (draftPresenceListeners.size === 0) {
			window.removeEventListener("storage", handleDraftStorageEvent);
		}
	};
};

const isDraftStored = (key: string): boolean => {
	try {
		return localStorage.getItem(key) !== null;
	} catch {
		return false;
	}
};

/**
 * Use instead of `localStorage.setItem` for draft keys so `useHasStoredDraft`
 * subscribers update. Remove the key rather than store content the composer
 * would not show, because any stored key counts as a draft. Throws whatever
 * `localStorage.setItem` throws.
 */
export function setDraftItem(key: string, value: string) {
	const wasStored = isDraftStored(key);
	localStorage.setItem(key, value);
	if (!wasStored) {
		notifyDraftPresenceChanged();
	}
}

/**
 * Use instead of `localStorage.removeItem` for draft keys so
 * `useHasStoredDraft` subscribers update.
 */
export function removeDraftItem(key: string) {
	const wasStored = isDraftStored(key);
	localStorage.removeItem(key);
	if (wasStored) {
		notifyDraftPresenceChanged();
	}
}

/**
 * Whether any of `keys` holds a stored draft, in this tab or another.
 * Subscribers update only when a key gains or loses its draft, not when a
 * stored draft is edited.
 */
export function useHasStoredDraft(keys: readonly string[]): boolean {
	return useSyncExternalStore(subscribeToDraftPresence, () =>
		keys.some(isDraftStored),
	);
}

/** @internal Exported for testing. */
export const draftInputStorageKeyPrefix = "agents.draft-input.";

/** The localStorage key of a chat's composer draft. */
export const draftInputStorageKey = (chatID: string) =>
	`${draftInputStorageKeyPrefix}${chatID}`;

/**
 * Read the persisted plain-text draft for a given chat ID.
 * Returns the text portion of the draft (stripping Lexical JSON
 * wrapper if present) for backward compatibility.
 */
export function getPersistedDraftInputValue(
	chatID: string | undefined,
): string {
	if (!chatID) {
		return "";
	}
	return parseStoredDraft(localStorage.getItem(draftInputStorageKey(chatID)))
		.text;
}

export type ParsedDraft = {
	/** Plain text content for inputValueRef / send-button checks. */
	text: string;
	/**
	 * The raw Lexical serialized editor state JSON string, if the
	 * stored draft was in the structured format. `undefined` for
	 * legacy plain-text drafts.
	 */
	editorState: string | undefined;
};

/**
 * Read a draft from localStorage and determine whether it is a
 * Lexical editor state (JSON with a `root` key) or a legacy
 * plain-text string.
 */
export function parseStoredDraft(raw: string | null): ParsedDraft {
	if (!raw) {
		return { text: "", editorState: undefined };
	}
	try {
		const parsed = JSON.parse(raw);
		if (parsed?.root?.type === "root") {
			return { text: extractPlainText(parsed), editorState: raw };
		}
	} catch {
		// Not JSON — treat as legacy plain-text draft.
	}
	return { text: raw, editorState: undefined };
}

/**
 * Recursively walk a serialized Lexical node tree and extract the
 * concatenated plain text. Mirrors `$getRoot().getTextContent()`
 * without needing a live editor instance.
 */
function extractTextFromNode(node: {
	text?: string;
	children?: Array<Record<string, unknown>>;
	type?: string;
}): string {
	// Leaf text node.
	if (typeof node.text === "string") {
		return node.text;
	}
	// LineBreakNode serializes as { type: "linebreak" } with no
	// text or children. Lexical's getTextContent() returns "\n".
	if (node.type === "linebreak") {
		return "\n";
	}
	// FileReferenceNode and other non-text leaves contribute
	// nothing to plain text, matching getTextContent() behavior.
	if (!node.children) {
		return "";
	}
	const childTexts = node.children.map((child) =>
		extractTextFromNode(child as typeof node),
	);
	// Join root-level children (paragraphs) with double
	// newlines, matching Lexical's getTextContent() behavior.
	if (node.type === "root") {
		return childTexts.join("\n\n");
	}
	return childTexts.join("");
}

function extractPlainText(state: { root?: Record<string, unknown> }): string {
	if (!state.root) {
		return "";
	}
	return extractTextFromNode(
		state.root as Parameters<typeof extractTextFromNode>[0],
	);
}

type SerializedNode = { type?: string; children?: SerializedNode[] };

const chipNodeTypes: ReadonlySet<string> = new Set([
	"file-reference",
	"skill-invocation",
]);

/**
 * The serialized file-reference and skill chip nodes of a Lexical editor
 * state, in document order. A plain-text or malformed state has none.
 */
export function getChipNodes(
	editorState: string | undefined,
): SerializedNode[] {
	if (!editorState) {
		return [];
	}

	let root: SerializedNode | undefined;
	try {
		root = JSON.parse(editorState)?.root;
	} catch {
		return [];
	}

	const nodes: SerializedNode[] = [];
	const collect = (node: SerializedNode) => {
		if (node.type !== undefined && chipNodeTypes.has(node.type)) {
			nodes.push(node);
		}
		node.children?.forEach(collect);
	};

	if (root) {
		collect(root);
	}
	return nodes;
}
