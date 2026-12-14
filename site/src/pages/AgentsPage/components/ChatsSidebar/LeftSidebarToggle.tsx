import { PanelLeftIcon } from "lucide-react";
import { TopBarActionButton } from "../TopBarActionButton";

type LeftSidebarToggleProps = {
	isOpen: boolean;
	onToggle: () => void;
	className?: string;
};

/** Shows and hides the chat list sidebar. */
export const LeftSidebarToggle: React.FC<LeftSidebarToggleProps> = ({
	isOpen,
	onToggle,
	className,
}) => (
	<TopBarActionButton
		onClick={onToggle}
		aria-label="Toggle sidebar"
		aria-expanded={isOpen}
		className={className}
	>
		<PanelLeftIcon />
	</TopBarActionButton>
);
