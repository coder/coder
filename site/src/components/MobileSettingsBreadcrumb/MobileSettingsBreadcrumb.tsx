import { cn } from "cn";
import { CheckIcon } from "lucide-react";
import { Fragment } from "react";
import { Link, type To } from "react-router";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import {
	Breadcrumb,
	BreadcrumbItem,
	BreadcrumbList,
	BreadcrumbSeparator,
} from "#/components/Breadcrumb/Breadcrumb";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";

/** A route available from a settings breadcrumb menu. */
export type MobileSettingsBreadcrumbMenuItem = Readonly<{
	label: string;
	to: To;
	current?: boolean;
	leadingIcon?: React.ReactNode;
	trailingIcon?: React.ReactNode;
	state?: unknown;
}>;

/** One visible breadcrumb, optionally with a route menu. */
export type MobileSettingsBreadcrumbItem = Readonly<{
	label: string;
	current?: boolean;
	menu?: readonly (MobileSettingsBreadcrumbMenuItem | "separator")[];
}>;

/** Marks the most specific route in a settings menu as current. */
export const markCurrentMobileSettingsBreadcrumbItem = (
	items: readonly (MobileSettingsBreadcrumbMenuItem | "separator")[],
	pathname: string,
): (MobileSettingsBreadcrumbMenuItem | "separator")[] => {
	const currentIndex = items.reduce(
		(current, item, index) => {
			if (item === "separator") {
				return current;
			}
			const path =
				typeof item.to === "string" ? item.to : (item.to.pathname ?? "");
			const isMatch =
				pathname === path || (path !== "/" && pathname.startsWith(`${path}/`));
			return isMatch && path.length > current.pathLength
				? { index, pathLength: path.length }
				: current;
		},
		{ index: -1, pathLength: -1 },
	);

	return items.map((item, index) =>
		item === "separator"
			? item
			: { ...item, current: index === currentIndex.index },
	);
};

type SettingsBreadcrumbDividerProps = {
	className?: string;
};

/** Separates a settings breadcrumb row from page content. */
export const SettingsBreadcrumbDivider: React.FC<
	SettingsBreadcrumbDividerProps
> = ({ className }) => (
	<div className={cn("h-px border-none bg-border", className)} />
);

type MobileSettingsBreadcrumbProps = {
	items: readonly MobileSettingsBreadcrumbItem[];
	className?: string;
};

/** Renders compact, route-aware settings breadcrumbs for narrow viewports. */
export const MobileSettingsBreadcrumb: React.FC<
	MobileSettingsBreadcrumbProps
> = ({ items, className }) => {
	return (
		<div className={className}>
			<Breadcrumb className="h-12 overflow-hidden">
				<BreadcrumbList className="m-0 h-full w-full flex-nowrap gap-1.5 overflow-hidden px-4">
					{items.map((item, index) => (
						<Fragment key={`${item.label}-${index}`}>
							<BreadcrumbItem className="min-w-0 shrink overflow-hidden">
								{item.menu ? (
									<DropdownMenu>
										<DropdownMenuTrigger asChild>
											<button
												type="button"
												className={cn(
													"group flex min-w-0 max-w-full cursor-pointer items-center gap-1 rounded-md border-0 bg-transparent p-0 text-left text-sm font-medium focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
													item.current
														? "text-content-primary"
														: "text-content-secondary",
												)}
											>
												<span className="min-w-0 truncate">{item.label}</span>
												<ChevronDownIcon
													aria-hidden="true"
													className="size-3.5 shrink-0 text-content-secondary"
												/>
											</button>
										</DropdownMenuTrigger>
										<DropdownMenuContent
											align="start"
											className="w-[min(20rem,calc(100vw-2rem))] max-w-[calc(100vw-2rem)] max-h-[min(16rem,var(--radix-popper-available-height))]"
										>
											{item.menu.map((menuItem, menuIndex) =>
												menuItem === "separator" ? (
													<DropdownMenuSeparator
														key={`separator-${menuIndex}`}
													/>
												) : (
													<DropdownMenuItem
														key={`${menuItem.label}-${menuIndex}`}
														asChild
														className={cn(
															"relative min-w-0 pr-8",
															menuItem.current && "text-content-primary",
														)}
													>
														<Link
															to={menuItem.to}
															state={menuItem.state}
															aria-current={
																menuItem.current ? "page" : undefined
															}
															className={cn(
																"flex min-w-0 items-center gap-2 no-underline",
																menuItem.current && "text-content-primary",
															)}
														>
															{menuItem.leadingIcon}
															<span className="min-w-0 flex-1 truncate">
																{menuItem.label}
															</span>
															{menuItem.trailingIcon}
															{menuItem.current && (
																<CheckIcon
																	aria-hidden="true"
																	className="absolute right-2 size-4"
																/>
															)}
														</Link>
													</DropdownMenuItem>
												),
											)}
										</DropdownMenuContent>
									</DropdownMenu>
								) : (
									<span
										className={cn(
											"block min-w-0 truncate text-sm font-medium",
											item.current
												? "text-content-primary"
												: "text-content-secondary",
										)}
									>
										{item.label}
									</span>
								)}
							</BreadcrumbItem>
							{index < items.length - 1 && (
								<BreadcrumbSeparator className="shrink-0 text-content-disabled" />
							)}
						</Fragment>
					))}
				</BreadcrumbList>
			</Breadcrumb>
			<SettingsBreadcrumbDivider />
		</div>
	);
};
