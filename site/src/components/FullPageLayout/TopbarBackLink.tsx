import { ChevronLeftIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { TopbarIconButton } from "./Topbar";

type TopbarBackLinkProps = {
	to: string;
	/** Says where the link goes. It is the tooltip and the accessible name. */
	label: string;
};

/** The back arrow at the start of a full-page top bar. */
export const TopbarBackLink: React.FC<TopbarBackLinkProps> = ({
	to,
	label,
}) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<TopbarIconButton asChild>
				<RouterLink to={to} aria-label={label}>
					<ChevronLeftIcon />
				</RouterLink>
			</TopbarIconButton>
		</TooltipTrigger>
		<TooltipContent side="bottom">{label}</TooltipContent>
	</Tooltip>
);
