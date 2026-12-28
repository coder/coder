import { cn } from "cn";
import { ChevronLeftIcon, ChevronRightIcon } from "lucide-react";
import { useId } from "react";
import { Button } from "#/components/Button/Button";
import { InlineMarkdown } from "#/components/Markdown/InlineMarkdown";
import {
	readableForegroundColor,
	readableForegroundOpacity,
} from "#/utils/colors";

type AnnouncementBannerViewProps = {
	message: string;
	backgroundColor: string;
	/** Shows previous and next controls when several banners share one slot. */
	pagination?: {
		index: number;
		total: number;
		onPrevious: () => void;
		onNext: () => void;
	};
};

const BannerNavButton: React.FC<React.ComponentProps<typeof Button>> = (
	props,
) => (
	<Button
		variant="subtle"
		size="icon"
		className="text-(--banner-fg) not-aria-disabled:hover:text-(--banner-fg) not-aria-disabled:hover:bg-[color-mix(in_srgb,var(--banner-fg)_12%,transparent)]"
		{...props}
	/>
);

export const AnnouncementBannerView: React.FC<AnnouncementBannerViewProps> = ({
	message,
	backgroundColor,
	pagination,
}) => {
	const counterId = useId();
	return (
		<div
			className={cn(
				"flex items-center gap-2",
				pagination ? "px-2 py-2" : "p-3",
			)}
			style={{
				backgroundColor,
				"--banner-fg": readableForegroundColor(backgroundColor),
				"--banner-body-mix": `${readableForegroundOpacity(backgroundColor, 0.8) * 100}%`,
			}}
			data-test-id="service-banner"
		>
			{pagination && (
				<BannerNavButton
					aria-label="Previous announcement"
					onClick={pagination.onPrevious}
				>
					<ChevronLeftIcon />
				</BannerNavButton>
			)}
			<div
				className={cn(
					"mx-auto min-w-0 text-center font-normal text-sm",
					"text-[color-mix(in_srgb,var(--banner-fg)_var(--banner-body-mix),transparent)]",
					"[&_a]:text-(--banner-fg) [&_a:visited]:text-(--banner-fg)",
					"[&_a]:ml-1 [&_a]:rounded-sm [&_a]:px-1 [&_a]:py-0 [&_a]:my-0 [&_a]:leading-5",
					"[&_a]:underline [&_a]:underline-offset-2 [&_a]:decoration-[color-mix(in_srgb,var(--banner-fg)_40%,transparent)]",
					"[&_a:hover]:bg-[color-mix(in_srgb,var(--banner-fg)_12%,transparent)] [&_a:hover]:after:hidden",
				)}
				role={pagination ? "group" : undefined}
				aria-roledescription={pagination ? "slide" : undefined}
				aria-labelledby={pagination ? counterId : undefined}
				aria-live={pagination ? "polite" : undefined}
				aria-atomic={pagination ? true : undefined}
			>
				{pagination && (
					<span
						id={counterId}
						className="mr-2 inline-block rounded-sm bg-[color-mix(in_srgb,var(--banner-fg)_12%,transparent)] px-1.5 py-0.5 font-mono text-xs tabular-nums"
					>
						<span className="sr-only">Announcement </span>
						{pagination.index + 1} of {pagination.total}
					</span>
				)}
				{pagination && <span className="sr-only">: </span>}
				<InlineMarkdown>{message}</InlineMarkdown>
			</div>
			{pagination && (
				<BannerNavButton
					aria-label="Next announcement"
					onClick={pagination.onNext}
				>
					<ChevronRightIcon />
				</BannerNavButton>
			)}
		</div>
	);
};
