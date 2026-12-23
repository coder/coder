import { cn } from "cn";
import { ChevronDownIcon } from "lucide-react";

export const PINNED_SECTION_KEY = "Pinned";

export const getSectionToggleTestId = (sectionKey: string) =>
	`agents-section-toggle-${sectionKey.replaceAll(" ", "-")}`;

type ChatSectionHeaderProps = {
	readonly label: string;
	readonly count: number;
	readonly expanded: boolean;
	readonly onToggle: () => void;
	readonly testId: string;
	readonly ref?: React.Ref<HTMLButtonElement>;
};

/** A sidebar section's toggle, which shows its label and item count. */
export const ChatSectionHeader: React.FC<ChatSectionHeaderProps> = ({
	label,
	count,
	expanded,
	onToggle,
	testId,
	ref,
}) => {
	const actionLabel = expanded ? "Collapse" : "Expand";
	return (
		<div className="group/header mb-1 ml-2.5 mr-1.5 flex h-7 items-center text-xs text-content-secondary">
			<button
				ref={ref}
				type="button"
				className="flex h-7 min-w-0 flex-1 cursor-pointer appearance-none items-center rounded-md bg-transparent p-0 text-left font-sans text-xs font-medium text-current focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link [@media(hover:hover)]:group-hover/header:text-content-primary"
				aria-expanded={expanded}
				aria-label={`${actionLabel} ${label} section`}
				data-testid={testId}
				onClick={onToggle}
			>
				<span className="min-w-0 flex-1 truncate">
					{label} ({count})
				</span>
				<span className="flex h-6 w-7 shrink-0 items-center justify-end">
					<ChevronDownIcon
						aria-hidden="true"
						className={cn(
							"size-3.5 text-current transition-transform",
							expanded && "rotate-180",
						)}
					/>
				</span>
			</button>
		</div>
	);
};
