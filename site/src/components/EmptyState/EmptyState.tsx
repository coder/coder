import { cn } from "cn";

export type EmptyStateProps = React.ComponentProps<"div"> & {
	message: string;
	heading?: "h2" | "h3" | "h4" | "h5" | "h6";
	/** Longer optional description to display below the message */
	description?: string | React.ReactNode;
	cta?: React.ReactNode;
	image?: React.ReactNode;
	isCompact?: boolean;
};

/**
 * Component to place on screens or in lists that have no content. Optionally
 * provide a button that would allow the user to return from where they were,
 * or to add an item that they currently have none of.
 */
export const EmptyState: React.FC<EmptyStateProps> = ({
	message,
	heading: Heading = "h5",
	description,
	cta,
	image,
	isCompact,
	className,
	...attrs
}) => {
	return (
		<div
			className={cn(
				"overflow-hidden flex flex-col justify-center items-center text-center min-h-96 py-20 px-10 relative",
				isCompact && "min-h-44 py-2.5",
				className,
			)}
			{...attrs}
		>
			<Heading className="m-0 font-medium text-content-primary text-lg">
				{message}
			</Heading>
			{description && (
				<p className="mt-4 max-w-md text-content-secondary text-sm">
					{description}
				</p>
			)}
			{cta && <div className="mt-6">{cta}</div>}
			{image}
		</div>
	);
};
