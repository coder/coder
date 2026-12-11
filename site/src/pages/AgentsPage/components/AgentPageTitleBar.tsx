import { cn } from "cn";

/**
 * A page's title row and, on mobile, its top bar. A floating AgentPageHeader
 * overlays its back link here, so height and left padding match that row.
 */
export const AgentPageTitleBar: React.FC<React.ComponentProps<"header">> = ({
	className,
	...props
}) => (
	<header
		className={cn(
			"max-sm:h-10 max-sm:shrink-0 max-sm:pr-4 max-sm:pl-13",
			className,
		)}
		{...props}
	/>
);
