import { cn } from "cn";

type AgentCreateFormFrameProps = React.PropsWithChildren<{
	isProjectPage: boolean;
	isNewChatComposerScreen: boolean;
}>;

/** Centers the new-chat composer in the page's available content area. */
export const AgentCreateFormFrame: React.FC<AgentCreateFormFrameProps> = ({
	children,
	isProjectPage,
	isNewChatComposerScreen,
}) => (
	<div
		className={cn(
			"order-last -mt-0.5 flex min-h-0 flex-none items-end justify-center overflow-auto px-4 pt-0.5 pb-4 sm:order-0 sm:h-full sm:flex-1 sm:items-center",
			!isProjectPage && !isNewChatComposerScreen && "hidden sm:flex",
			isNewChatComposerScreen && "min-h-0 flex-1 items-center",
		)}
	>
		<div className="mx-auto w-full max-w-3xl">{children}</div>
	</div>
);
