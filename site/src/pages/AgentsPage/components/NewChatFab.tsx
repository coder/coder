import { cn } from "cn";
import { SquarePenIcon } from "lucide-react";
import { Button } from "#/components/Button/Button";

type NewChatFabProps = {
	readonly disabled?: boolean;
	readonly onPointerActivation?: () => void;
	readonly onClick: () => void;
};

export const NewChatFab: React.FC<NewChatFabProps> = ({
	disabled,
	onPointerActivation,
	onClick,
}) => (
	<Button
		variant="default"
		size="xs"
		aria-label="New"
		disabled={disabled}
		onClick={(event) => {
			if (event.detail > 0) {
				onPointerActivation?.();
			}
			onClick();
		}}
		className={cn(
			"absolute right-4 bottom-4 z-20 h-8 min-w-0 gap-1.5 rounded-md px-2.5 py-0",
			"bg-content-primary text-[13px] font-medium text-surface-primary shadow-md",
			"[&>svg]:size-icon-sm [&>svg]:p-0 sm:hidden",
		)}
	>
		<SquarePenIcon aria-hidden="true" />
		New
	</Button>
);
