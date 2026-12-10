import { cn } from "cn";
import { Button, type ButtonProps } from "#/components/Button/Button";

/**
 * Outlined icon button for the bars at the top of the Agents page. Stays
 * filled while `aria-expanded` is true, so while what it opens shows.
 */
export const TopBarActionButton: React.FC<
	Omit<ButtonProps, "variant" | "size">
> = ({ className, ...props }) => (
	<Button
		{...props}
		variant="outline"
		size="icon"
		className={cn(
			"aria-expanded:bg-surface-tertiary aria-expanded:hover:bg-surface-tertiary",
			className,
		)}
	/>
);
