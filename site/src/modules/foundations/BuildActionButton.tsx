import { cn } from "cn";
import { useId } from "react";
import { Button, type ButtonProps } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";

type BuildActionButtonProps = Omit<ButtonProps, "disabled"> & {
	/** Why the action is unavailable. Omit it while the action is available. */
	disabledReason?: string;
	isLoading?: boolean;
};

/**
 * A button that stays focusable while unavailable or busy, so keyboard and
 * screen reader users keep their place and can reach the reason in its
 * tooltip and description.
 */
export const BuildActionButton: React.FC<BuildActionButtonProps> = ({
	disabledReason,
	isLoading = false,
	onClick,
	className,
	children,
	...buttonProps
}) => {
	const reasonId = useId();
	const hasReason = disabledReason !== undefined;
	const isUnavailable = hasReason || isLoading;

	return (
		<>
			<Tooltip>
				<TooltipTrigger asChild>
					<Button
						{...buttonProps}
						aria-disabled={isUnavailable || undefined}
						aria-busy={isLoading || undefined}
						aria-describedby={hasReason ? reasonId : undefined}
						onClick={isUnavailable ? undefined : onClick}
						className={cn(
							"aria-disabled:cursor-not-allowed aria-disabled:text-content-disabled",
							"aria-disabled:bg-transparent aria-disabled:hover:bg-transparent",
							"aria-disabled:border aria-disabled:border-solid aria-disabled:border-border",
							className,
						)}
					>
						<Spinner loading={isLoading} />
						{children}
					</Button>
				</TooltipTrigger>
				{hasReason && <TooltipContent>{disabledReason}</TooltipContent>}
			</Tooltip>
			{hasReason && (
				<span id={reasonId} className="sr-only">
					{disabledReason}
				</span>
			)}
		</>
	);
};
