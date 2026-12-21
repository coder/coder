/**
 * Copied from shadc/ui on 04/16/2025
 * @see {@link https://ui.shadcn.com/docs/components/slider}
 */

import { cn } from "cn";
import { Slider as SliderPrimitive } from "radix-ui";

type ThumbProps = React.ComponentProps<typeof SliderPrimitive.Thumb>;
type SliderProps = React.ComponentProps<typeof SliderPrimitive.Root> & {
	trackClassName?: string;
	rangeClassName?: string;
	thumbProps?: (index: number) => ThumbProps;
};

/** A range control with one thumb per value and optional track markers. */
export const Slider: React.FC<SliderProps> = ({
	className,
	trackClassName,
	rangeClassName,
	thumbProps,
	children,
	...props
}) => {
	const thumbCount = props.value?.length ?? props.defaultValue?.length ?? 1;

	return (
		<SliderPrimitive.Root
			className={cn(
				"relative flex w-full touch-none select-none items-center h-1.5",
				className,
			)}
			{...props}
		>
			<SliderPrimitive.Track
				className={cn(
					"relative h-2 w-full grow overflow-hidden rounded-full bg-surface-secondary data-disabled:opacity-40",
					trackClassName,
				)}
			>
				<SliderPrimitive.Range
					className={cn("absolute h-full bg-content-primary", rangeClassName)}
				/>
			</SliderPrimitive.Track>
			{children}
			{Array.from({ length: thumbCount }, (_, index) => {
				const thumb = thumbProps?.(index);
				return (
					<SliderPrimitive.Thumb
						key={`slider-thumb-${index}`}
						{...thumb}
						className={cn(
							"block size-4 rounded-full border border-surface-invert-secondary bg-surface-primary shadow transition-colors",
							"focus-visible:outline-hidden hover:border-content-primary",
							"focus-visible:ring-0 focus-visible:ring-content-primary focus-visible:ring-offset-surface-primary",
							"disabled:pointer-events-none data-disabled:opacity-100 data-disabled:border-border",
							thumb?.className,
						)}
					/>
				);
			})}
		</SliderPrimitive.Root>
	);
};
