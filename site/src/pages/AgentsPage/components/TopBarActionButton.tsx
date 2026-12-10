import { cn } from "cn";
import { Button, type ButtonProps } from "#/components/Button/Button";

/**
 * Subtle icon button for the bars at the top of the Agents page.
 */
export const TopBarActionButton: React.FC<
	Omit<ButtonProps, "variant" | "size">
> = ({ className, ...props }) => (
	<Button
		{...props}
		variant="subtle"
		size="icon"
		className={cn(
			"size-7 min-w-0 text-content-secondary hover:text-content-primary",
			className,
		)}
	/>
);
