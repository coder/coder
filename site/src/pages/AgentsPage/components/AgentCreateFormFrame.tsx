import { cn } from "cn";

type AgentCreateFormFrameProps = React.PropsWithChildren<{
	className?: string;
}>;

/** Centers the new-chat composer in the page's available content area. */
export const AgentCreateFormFrame: React.FC<AgentCreateFormFrameProps> = ({
	children,
	className,
}) => (
	<div
		className={cn(
			"order-last -mt-0.5 flex min-h-0 flex-none items-end justify-center overflow-auto px-4 pt-0.5 pb-4 sm:order-0 sm:h-full sm:flex-1 sm:items-center",
			className,
		)}
	>
		<div className="mx-auto w-full max-w-3xl">{children}</div>
	</div>
);
