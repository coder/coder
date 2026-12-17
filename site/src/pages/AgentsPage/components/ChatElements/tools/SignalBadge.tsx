import { OctagonXIcon } from "lucide-react";
import type React from "react";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { signalTooltipLabel } from "./utils";

type SignalBadgeProps = {
	signal: "kill" | "terminate";
};

/** Row badge for a process stopped by a signal, named by that signal. */
export const SignalBadge: React.FC<SignalBadgeProps> = ({ signal }) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<span
				aria-label={signalTooltipLabel(signal)}
				role="img"
				className="flex shrink-0 items-center text-content-secondary"
			>
				<OctagonXIcon aria-hidden className="size-3.5 shrink-0" />
			</span>
		</TooltipTrigger>
		<TooltipContent>{signalTooltipLabel(signal)}</TooltipContent>
	</Tooltip>
);
