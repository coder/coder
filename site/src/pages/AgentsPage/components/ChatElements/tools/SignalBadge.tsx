import { OctagonXIcon } from "lucide-react";
import type React from "react";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import type { MergedTool } from "../../ChatConversation/types";
import { signalTooltipLabel } from "./utils";

type SignalBadgeProps = {
	signal: NonNullable<MergedTool["killedBySignal"]>;
};

/** Row badge for a process stopped by a signal, named by that signal. */
export const SignalBadge: React.FC<SignalBadgeProps> = ({ signal }) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<OctagonXIcon
				aria-label={signalTooltipLabel(signal)}
				role="img"
				className="size-3.5 shrink-0 text-content-secondary"
			/>
		</TooltipTrigger>
		<TooltipContent>{signalTooltipLabel(signal)}</TooltipContent>
	</Tooltip>
);
