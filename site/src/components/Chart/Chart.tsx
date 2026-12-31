/**
 * Copied from shadc/ui on 01/13/2025
 * @see {@link https://ui.shadcn.com/docs/components/chart}
 */

import { cn } from "cn";
import {
	createContext,
	useCallback,
	useContext,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import * as RechartsPrimitive from "recharts";
import { formatDate } from "#/utils/time";

// Format: { THEME_NAME: CSS_SELECTOR }
const THEMES = { light: "", dark: ".dark" } as const;

export type ChartConfig = {
	[k in string]: {
		label?: React.ReactNode;
		icon?: React.ComponentType;
	} & (
		| { color?: string; theme?: never }
		| { color?: never; theme: Record<keyof typeof THEMES, string> }
	);
};

type ChartContextProps = {
	config: ChartConfig;
	// The mounted active point. It takes focus if a focused one is removed.
	activePoint: React.RefObject<SVGGElement | null>;
	// Set when Shift+Tab returns focus to the svg; cleared on the next key press.
	chartFocusedFromInside: React.RefObject<boolean>;
};

const ChartContext = createContext<ChartContextProps | null>(null);

function useChart() {
	const context = useContext(ChartContext);

	if (!context) {
		throw new Error("useChart must be used within a <ChartContainer />");
	}

	return context;
}

type ChartContainerProps = Omit<
	React.ComponentProps<"div">,
	"children" | "onFocus" | "onKeyDown"
> &
	Pick<
		React.ComponentProps<typeof RechartsPrimitive.ResponsiveContainer>,
		"children"
	> & {
		config: ChartConfig;
	};

export const ChartContainer: React.FC<ChartContainerProps> = ({
	id,
	className,
	children,
	config,
	...props
}) => {
	const uniqueId = useId();
	const chartId = `chart-${id || uniqueId.replace(/:/g, "")}`;
	const activePoint = useRef<SVGGElement>(null);
	const chartFocusedFromInside = useRef(false);
	const contextValue = { config, activePoint, chartFocusedFromInside };

	return (
		<ChartContext.Provider value={contextValue}>
			<div
				data-chart={chartId}
				// Shift+Tab from a point lands on the svg. Keep focus there, not on the
				// point recharts then shows, until the next key press. Focus from
				// outside goes to the point already shown, which does not remount.
				onFocus={(event) => {
					const from = event.relatedTarget;
					const fromInside =
						from instanceof Node && event.currentTarget.contains(from);
					chartFocusedFromInside.current = fromInside;
					if (!fromInside) {
						focusFromChart(activePoint.current);
					}
				}}
				onKeyDown={() => {
					chartFocusedFromInside.current = false;
				}}
				className={cn(
					"flex aspect-video justify-center text-xs",
					"[&_.recharts-cartesian-axis-tick_text]:fill-content-secondary",
					"[&_.recharts-cartesian-grid_line[stroke='#ccc']]:stroke-border/50",
					"[&_.recharts-curve.recharts-tooltip-cursor]:stroke-border",
					"[&_.recharts-dot[stroke='#fff']]:stroke-transparent",
					"[&_.recharts-layer]:outline-hidden",
					"[&_.recharts-polar-grid_[stroke='#ccc']]:stroke-border",
					"[&_.recharts-radial-bar-background-sector]:fill-surface-secondary",
					"[&_.recharts-rectangle.recharts-tooltip-cursor]:fill-surface-secondary",
					"[&_.recharts-reference-line_[stroke='#ccc']]:stroke-border",
					"[&_.recharts-sector[stroke='#fff']]:stroke-transparent",
					"[&_.recharts-sector]:outline-hidden",
					"[&_.recharts-surface]:outline-hidden",
					"[&_.recharts-surface:focus-visible]:outline-2 [&_.recharts-surface:focus-visible]:outline-solid [&_.recharts-surface:focus-visible]:outline-content-link",
					"[&_.recharts-text]:fill-content-secondary [&_.recharts-text]:font-medium",
					"[&_.recharts-cartesian-axis-line]:stroke-[hsl(var(--border-default))]",
					className,
				)}
				{...props}
			>
				<ChartStyle id={chartId} config={config} />
				<RechartsPrimitive.ResponsiveContainer>
					{children}
				</RechartsPrimitive.ResponsiveContainer>
			</div>
		</ChartContext.Provider>
	);
};

const ChartStyle = ({ id, config }: { id: string; config: ChartConfig }) => {
	const colorConfig = Object.entries(config).filter(
		([, config]) => config.theme || config.color,
	);

	if (!colorConfig.length) {
		return null;
	}

	return (
		<style
			// oxlint-disable-next-line react/no-danger -- This renders generated chart CSS, which is safe in this case because we control the inputs
			dangerouslySetInnerHTML={{
				__html: Object.entries(THEMES)
					.map(
						([theme, prefix]) => `
${prefix} [data-chart=${id}] {
${colorConfig
	.map(([key, itemConfig]) => {
		const color =
			itemConfig.theme?.[theme as keyof typeof itemConfig.theme] ||
			itemConfig.color;
		return color ? `  --color-${key}: ${color};` : null;
	})
	.join("\n")}
}`,
					)
					.join("\n"),
			}}
		/>
	);
};

/**
 * Builds the `desc` for a daily chart: a summary of the date range and a hint
 * about the keyboard navigation provided by recharts' `accessibilityLayer`.
 */
export function getDailyChartDescription(
	summary: string,
	dates: readonly string[],
): string {
	const hint = "Use the left and right arrow keys to read each day.";
	if (dates.length === 0) {
		return `${summary}. ${hint}`;
	}
	const format = (date: string) =>
		formatDate(new Date(date), {
			hour: undefined,
			minute: undefined,
			second: undefined,
		});
	return `${summary} from ${format(dates[0])} to ${format(dates[dates.length - 1])}. ${hint}`;
}

// recharts draws a y-axis tick label this far from the plot: the tick line
// length (6px by default, kept even when `tickLine` is false) plus `tickMargin`.
const yAxisTickSize = 6;
// The recharts 2 `YAxis` default width. An explicit `width={undefined}` renders
// NaN coordinates instead of falling back to it.
const defaultYAxisWidth = 60;

/**
 * Returns a `YAxis` width that fits the widest tick label rendered inside
 * `containerRef`, instead of recharts 2's fixed 60px, which it returns until
 * labels can be measured.
 */
export function useYAxisWidth(
	containerRef: React.RefObject<HTMLElement | null>,
	tickMargin: number,
): number {
	const [width, setWidth] = useState(defaultYAxisWidth);

	useEffect(() => {
		const container = containerRef.current;
		if (!container) {
			return;
		}

		const measure = () => {
			const labels = container.querySelectorAll<SVGTextElement>(
				".recharts-yAxis .recharts-cartesian-axis-tick-value",
			);
			let widest = 0;
			for (const label of labels) {
				// jsdom does not implement getBBox.
				if (typeof label.getBBox !== "function") {
					return;
				}
				widest = Math.max(widest, label.getBBox().width);
			}
			// No labels yet, all labels empty, or the chart is hidden.
			if (widest === 0) {
				return;
			}
			setWidth(Math.ceil(widest) + yAxisTickSize + tickMargin);
		};

		// Labels render after ResponsiveContainer sizes itself and change with the
		// data. Ticks depend on the chart height, not this width, so one update
		// settles it.
		const observer = new MutationObserver(() => {
			// Commit the new width before the browser paints the chart at the
			// default width.
			flushSync(measure);
		});
		observer.observe(container, {
			childList: true,
			subtree: true,
			characterData: true,
		});
		measure();
		// A late web font load changes label widths without a DOM change. jsdom
		// has no `document.fonts.ready`.
		let active = true;
		void document.fonts?.ready?.then(() => {
			if (active) {
				measure();
			}
		});

		return () => {
			active = false;
			observer.disconnect();
		};
	}, [containerRef, tickMargin]);

	return width;
}

type ChartActivePointProps = {
	/** Accessible name of the point. Match the tooltip text. */
	label: string;
	/** The SVG shape recharts would render for the active point. */
	children: React.ReactNode;
};

/**
 * Wraps an `activeDot` or `activeBar` shape in a focusable `img` named
 * `label`. recharts' `accessibilityLayer` leaves focus on the chart's `<svg>`,
 * so this moves focus to the point when the chart or the previous point had
 * it, and screen readers announce each point as the arrow keys move.
 */
export const ChartActivePoint: React.FC<ChartActivePointProps> = ({
	label,
	children,
}) => (
	// A new element per point, so focus moves and screen readers announce it.
	<FocusablePoint key={label} label={label}>
		{children}
	</FocusablePoint>
);

const focusFromChart = (point: SVGGElement | null) => {
	if (point && document.activeElement === point.ownerSVGElement) {
		point.focus({ preventScroll: true });
	}
};

/**
 * Builds an `activeDot` that renders recharts' dot as a `ChartActivePoint`
 * named by `getLabel`.
 */
export const chartActiveDot =
	<T,>(getLabel: (point: T) => string) =>
	({ payload, ...props }: RechartsPrimitive.DotProps & { payload: T }) => (
		<ChartActivePoint label={getLabel(payload)}>
			<RechartsPrimitive.Dot {...props} />
		</ChartActivePoint>
	);

const FocusablePoint: React.FC<ChartActivePointProps> = ({
	label,
	children,
}) => {
	const { activePoint, chartFocusedFromInside } = useChart();
	const ref = useRef<SVGGElement>(null);

	// Layout cleanup runs before React removes the node, so focus is still on
	// it here when the point goes away.
	useLayoutEffect(() => {
		const point = ref.current;
		const chart = point?.ownerSVGElement;
		activePoint.current = point;
		return () => {
			if (activePoint.current === point) {
				activePoint.current = null;
			}
			if (!point || document.activeElement !== point) {
				return;
			}
			const fromKeyboard = point.matches(":focus-visible");
			// After the commit, hand dropped focus to the replacement point. Only
			// keyboard focus returns to the svg, since that re-shows the tooltip.
			queueMicrotask(() => {
				const target = activePoint.current ?? (fromKeyboard ? chart : null);
				if (document.activeElement === document.body && target?.isConnected) {
					target.focus({ preventScroll: true });
				}
			});
		};
	}, [activePoint]);

	// Tabbing into the chart focuses its svg, then recharts shows this point.
	useEffect(() => {
		if (!chartFocusedFromInside.current) {
			focusFromChart(ref.current);
		}
	}, [chartFocusedFromInside]);

	return (
		<g
			ref={ref}
			role="img"
			aria-label={label}
			tabIndex={-1}
			// recharts' chart onFocus moves the highlight back to its keyboard
			// index, which would undo pointer hover whenever a point takes focus.
			onFocus={(event) => event.stopPropagation()}
			className="outline-hidden focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-solid focus-visible:outline-content-link"
		>
			{children}
		</g>
	);
};

type RechartsTooltipProps = React.ComponentProps<
	typeof RechartsPrimitive.Tooltip
>;

type ChartTooltipProps = Omit<RechartsTooltipProps, "content"> & {
	/** Renders the tooltip body from the props Recharts gives the content. */
	content: (props: RechartsTooltipProps) => React.ReactNode;
};

/**
 * Recharts tooltip that the pointer can reach (WCAG 1.4.13). It is centered
 * above the active point at the top of the plot, and keeps that point while
 * hovered. Recharts dismisses it on Escape.
 */
export const ChartTooltip: React.FC<ChartTooltipProps> = ({
	coordinate,
	viewBox,
	content,
	...props
}) => {
	const [width, setWidth] = useState(0);
	// Stable so React does not recreate the observer on every render.
	const measureContent = useCallback((node: HTMLDivElement | null) => {
		if (!node) {
			return;
		}
		const observer = new ResizeObserver(() => {
			// Keep the last width while the content is hidden and empty.
			if (node.offsetWidth > 0) {
				setWidth(node.offsetWidth);
			}
		});
		observer.observe(node);
		return () => observer.disconnect();
	}, []);

	const plotX = viewBox?.x ?? 0;
	const maxX = plotX + Math.max((viewBox?.width ?? 0) - width, 0);
	const x = Math.max(plotX, Math.min((coordinate?.x ?? 0) - width / 2, maxX));

	return (
		<RechartsPrimitive.Tooltip
			isAnimationActive={false}
			{...props}
			coordinate={coordinate}
			viewBox={viewBox}
			position={{ x, y: viewBox?.y ?? 0 }}
			content={
				<HoverableTooltipContent
					containerRef={measureContent}
					renderContent={content}
				/>
			}
		/>
	);
};
// Recharts finds the tooltip among chart children by display name.
ChartTooltip.displayName = "Tooltip";

type HoverableTooltipContentProps = RechartsTooltipProps & {
	containerRef: React.Ref<HTMLDivElement>;
	renderContent: ChartTooltipProps["content"];
};

// Recharts keeps its wrapper at pointer-events: none, so only the visible
// content is hoverable. Stopping mousemove here keeps the chart from moving
// the active point while the pointer is over the tooltip.
const HoverableTooltipContent: React.FC<HoverableTooltipContentProps> = ({
	containerRef,
	renderContent,
	...props
}) => (
	<div
		ref={containerRef}
		className="pointer-events-auto"
		onMouseMove={(event) => event.stopPropagation()}
	>
		{renderContent(props)}
	</div>
);

type ChartTooltipContentProps = React.ComponentProps<
	typeof RechartsPrimitive.Tooltip
> & {
	className?: string;
	color?: string;
	hideLabel?: boolean;
	hideIndicator?: boolean;
	indicator?: "line" | "dot" | "dashed";
	nameKey?: string;
	labelKey?: string;
};

export const ChartTooltipContent: React.FC<ChartTooltipContentProps> = ({
	active,
	payload,
	formatter,
	className,
	color,
	hideLabel = false,
	hideIndicator = false,
	indicator = "dot",
	nameKey,
	labelKey,
	label,
	labelFormatter,
	labelClassName,
}) => {
	const { config } = useChart();

	const tooltipLabel = useMemo(() => {
		if (hideLabel || !payload?.length) {
			return null;
		}

		const [item] = payload;
		const key = `${labelKey || item.dataKey || item.name || "value"}`;
		const itemConfig = getPayloadConfigFromPayload(config, item, key);
		const value =
			!labelKey && typeof label === "string"
				? config[label as keyof typeof config]?.label || label
				: itemConfig?.label;

		if (labelFormatter) {
			return (
				<div className={cn("font-medium", labelClassName)}>
					{labelFormatter(value, payload)}
				</div>
			);
		}

		if (!value) {
			return null;
		}

		return <div className={cn("font-medium", labelClassName)}>{value}</div>;
	}, [
		label,
		labelFormatter,
		payload,
		hideLabel,
		labelClassName,
		config,
		labelKey,
	]);

	if (!active || !payload?.length) {
		return null;
	}

	const nestLabel = payload.length === 1 && indicator !== "dot";

	return (
		<div
			className={cn(
				"grid min-w-32 items-start gap-1 rounded-lg border bg-surface-primary px-3 py-2 text-xs shadow-xl",
				className,
			)}
		>
			{!nestLabel ? tooltipLabel : null}
			<div className="grid gap-1.5">
				{payload.map((item, index) => {
					const key = `${nameKey || item.name || item.dataKey || "value"}`;
					const itemConfig = getPayloadConfigFromPayload(config, item, key);
					const indicatorColor = color || item.payload.fill || item.color;

					return (
						<div
							key={item.dataKey}
							className={cn(
								"flex w-full flex-wrap items-stretch gap-2 [&>svg]:size-2.5 [&>svg]:text-content-secondary",
								indicator === "dot" && "items-center",
							)}
						>
							{formatter && item?.value !== undefined && item.name ? (
								formatter(item.value, item.name, item, index, item.payload)
							) : (
								<>
									{itemConfig?.icon ? (
										<itemConfig.icon />
									) : (
										!hideIndicator && (
											<div
												className={cn(
													"shrink-0 rounded-xs border-(--color-border) bg-(--color-bg)",
													{
														"size-2.5": indicator === "dot",
														"w-1": indicator === "line",
														"w-0 border-[1.5px] border-dashed bg-transparent":
															indicator === "dashed",
														"my-0.5": nestLabel && indicator === "dashed",
													},
												)}
												style={{
													"--color-bg": indicatorColor,
													"--color-border": indicatorColor,
												}}
											/>
										)
									)}
									<div
										className={cn(
											"flex flex-1 justify-between leading-none",
											nestLabel ? "items-end" : "items-center",
										)}
									>
										<div className="grid gap-1.5">
											{nestLabel ? tooltipLabel : null}
											<span className="text-content-secondary">
												{itemConfig?.label || item.name}
											</span>
										</div>
										{item.value && (
											<span className="font-mono font-medium tabular-nums text-content-primary">
												{item.value.toLocaleString()}
											</span>
										)}
									</div>
								</>
							)}
						</div>
					);
				})}
			</div>
		</div>
	);
};

// Helper to extract item config from a payload.
function getPayloadConfigFromPayload(
	config: ChartConfig,
	payload: unknown,
	key: string,
) {
	if (typeof payload !== "object" || payload === null) {
		return undefined;
	}

	const payloadPayload =
		"payload" in payload &&
		typeof payload.payload === "object" &&
		payload.payload !== null
			? payload.payload
			: undefined;

	let configLabelKey: string = key;

	if (
		key in payload &&
		typeof payload[key as keyof typeof payload] === "string"
	) {
		configLabelKey = payload[key as keyof typeof payload] as string;
	} else if (
		payloadPayload &&
		key in payloadPayload &&
		typeof payloadPayload[key as keyof typeof payloadPayload] === "string"
	) {
		configLabelKey = payloadPayload[
			key as keyof typeof payloadPayload
		] as string;
	}

	return configLabelKey in config
		? config[configLabelKey]
		: config[key as keyof typeof config];
}
