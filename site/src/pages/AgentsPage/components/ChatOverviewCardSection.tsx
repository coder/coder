import { ChevronDownIcon, ChevronRightIcon } from "lucide-react";
import { useId } from "react";
import {
	type OverviewSectionId,
	overviewSectionNames,
} from "../utils/overviewSections";

/** What every section of the card takes, whatever its rows are. */
export type ChatOverviewCardSectionProps = React.PropsWithChildren<{
	section: OverviewSectionId;
	/** Follows the section's name in its heading. */
	detail?: string;
	collapsed: boolean;
	onToggle: () => void;
}>;

/** A named section whose heading shows and hides its rows. */
export const ChatOverviewCardSection: React.FC<
	ChatOverviewCardSectionProps
> = ({ section, detail, collapsed, onToggle, children }) => {
	const headingId = useId();
	const contentId = useId();
	const ChevronIcon = collapsed ? ChevronRightIcon : ChevronDownIcon;
	return (
		<section aria-labelledby={headingId} className="flex flex-col px-1.5 py-2">
			<h3 id={headingId} className="m-0 flex">
				<button
					type="button"
					onClick={onToggle}
					aria-expanded={!collapsed}
					aria-controls={collapsed ? undefined : contentId}
					className="flex min-w-0 cursor-pointer items-center gap-1 rounded-md px-1.5 text-left text-xs font-medium leading-6 text-content-secondary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
				>
					<span className="truncate">
						{overviewSectionNames[section]}
						{detail && ` · ${detail}`}
					</span>
					<ChevronIcon aria-hidden className="size-3.5 shrink-0" />
				</button>
			</h3>
			{!collapsed && (
				<div id={contentId} className="flex flex-col">
					{children}
				</div>
			)}
		</section>
	);
};
