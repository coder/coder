/**
 * Copied from shadc/ui on 02/03/2025
 * @see {@link https://ui.shadcn.com/docs/components/table}
 */
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "cn";
import { Link as RouterLink } from "react-router";
import { Link } from "#/components/Link/Link";

type TableProps = React.ComponentProps<"table"> & {
	wrapperClassName?: string;
	wrapperProps?: Omit<React.ComponentProps<"div">, "children" | "className">;
};

export const Table: React.FC<TableProps> = ({
	className,
	wrapperClassName,
	wrapperProps,
	...props
}) => {
	return (
		<div
			{...wrapperProps}
			className={cn("relative w-full overflow-auto", wrapperClassName)}
		>
			<table
				className={cn(
					"w-full caption-bottom text-xs font-medium text-content-secondary border-separate border-spacing-0",
					className,
				)}
				{...props}
			/>
		</div>
	);
};

export const TableHeader: React.FC<React.ComponentProps<"thead">> = ({
	className,
	...props
}) => {
	return <thead className={cn("[&_td]:border-none", className)} {...props} />;
};

const tableBodyVariants = cva(null, {
	variants: {
		size: {
			lg: "[&>tr>*]:box-border [&>tr>*]:h-18",
		},
	},
});

type TableBodyProps = React.ComponentProps<"tbody"> &
	VariantProps<typeof tableBodyVariants>;

export const TableBody: React.FC<TableBodyProps> = ({
	className,
	size,
	...props
}) => {
	return (
		<tbody
			className={cn(
				"[&>tr>th]:border-t",
				// Select the outline by child position: a body row can start with a
				// scope="row" th, and td:first-of-type would skip it and treat the
				// second cell as the first.
				"[&>tr:first-of-type>*]:border-t [&>tr>*:first-child]:border-l",
				"[&>tr:last-child>*]:border-b [&>tr>*:last-child]:border-r",
				"[&>tr:first-of-type>*:first-child]:rounded-tl-md [&>tr:first-of-type>*:last-child]:rounded-tr-md",
				"[&>tr:last-child>*:first-child]:rounded-bl-md [&>tr:last-child>*:last-child]:rounded-br-md",
				tableBodyVariants({ size }),
				className,
			)}
			{...props}
		/>
	);
};

const tableRowVariants = cva(
	["border-b transition-colors", "data-[state=selected]:bg-surface-secondary"],
	{
		variants: {
			hover: {
				false: null,
				true: cn(
					"cursor-pointer outline-none hover:outline-solid hover:outline-1 -outline-offset-1 outline-border-secondary focus-visible:outline-solid focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-content-link",
					"first:rounded-t-md last:rounded-b-md",
				),
			},
		},
		defaultVariants: {
			hover: false,
		},
	},
);

export type TableRowProps = React.ComponentProps<"tr"> &
	VariantProps<typeof tableRowVariants>;

export const TableRow: React.FC<TableRowProps> = ({
	className,
	hover,
	...props
}) => {
	return (
		<tr
			className={cn(
				tableRowVariants({ hover }),
				"data-[state=selected]:bg-surface-secondary",
				className,
			)}
			{...props}
		/>
	);
};

export const TableHead: React.FC<React.ComponentProps<"th">> = ({
	className,
	scope = "col",
	...props
}) => {
	return (
		<th
			className={cn(
				"p-3 text-left align-middle font-semibold",
				"has-[[role=checkbox]]:pr-0 *:[[role=checkbox]]:translate-y-0.5",
				className,
			)}
			scope={scope}
			{...props}
		/>
	);
};

export const TableCell: React.FC<React.ComponentProps<"td">> = ({
	className,
	...props
}) => {
	return (
		<td
			{...props}
			className={cn(
				"border-t",
				"p-3 align-middle has-[[role=checkbox]]:pr-0 *:[[role=checkbox]]:translate-y-0.5",
				className,
			)}
		/>
	);
};

/**
 * Opens a clickable row's target for keyboard and screen reader users. Render
 * it on the row's name; `useClickableTableRow` only handles mouse clicks.
 */
export const TableRowLink: React.FC<
	React.ComponentProps<typeof RouterLink>
> = ({ className, onClick, onAuxClick, ...props }) => {
	return (
		<Link
			asChild
			showExternalIcon={false}
			className={cn(
				"my-0 py-0 pl-0 text-[length:inherit] leading-[inherit] font-[number:inherit] text-inherit visited:text-inherit",
				className,
			)}
		>
			<RouterLink
				// Without `event.stopPropagation()`, the row would handle each click twice.
				onClick={(event) => {
					event.stopPropagation();
					onClick?.(event);
				}}
				onAuxClick={(event) => {
					event.stopPropagation();
					onAuxClick?.(event);
				}}
				{...props}
			/>
		</Link>
	);
};
