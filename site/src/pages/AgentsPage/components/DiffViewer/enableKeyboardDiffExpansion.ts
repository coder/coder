const expansionLabels = {
	"data-expand-up": "Expand context above",
	"data-expand-down": "Expand context below",
	"data-expand-both": "Expand hidden context",
	"data-expand-all-button": "Expand all hidden context",
};

/** Makes Pierre's icon-only separator controls operable from the keyboard. */
export function enableKeyboardDiffExpansion(container: HTMLElement): void {
	for (const [attribute, label] of Object.entries(expansionLabels)) {
		for (const button of container.shadowRoot?.querySelectorAll<HTMLElement>(
			`[${attribute}]`,
		) ?? []) {
			button.tabIndex = 0;
			button.setAttribute("aria-label", label);
			button.onkeydown = (event) => {
				if (event.key !== "Enter" && event.key !== " ") return;
				event.preventDefault();
				// Hydration replaces the gutter, but the file stays mounted.
				container.tabIndex = -1;
				container.focus({ preventScroll: true });
				button.click();
			};
		}
	}
}
