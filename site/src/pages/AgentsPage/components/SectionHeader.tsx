export type SectionHeaderLevel = "title" | "page" | "section";

const headings = {
	title: {
		Heading: "h1",
		headingClass:
			"m-0 text-2xl font-semibold text-content-primary outline-hidden",
	},
	page: {
		Heading: "h2",
		headingClass: "m-0 text-lg font-medium text-content-primary",
	},
	section: {
		Heading: "h3",
		headingClass: "m-0 text-sm font-medium text-content-primary",
	},
} as const;

type SectionHeaderProps = {
	headingRef?: React.Ref<HTMLHeadingElement>;
	label: React.ReactNode;
	description?: string;
	descriptionId?: string;
	badge?: React.ReactNode;
	action?: React.ReactNode;
	level?: SectionHeaderLevel;
};

export const SectionHeader: React.FC<SectionHeaderProps> = ({
	label,
	description,
	descriptionId,
	badge,
	action,
	headingRef,
	level = "page",
}) => {
	const { Heading, headingClass } = headings[level];
	const descriptionClass =
		level === "section"
			? "m-0 mt-0.5 text-xs text-content-secondary"
			: "m-0 mt-0.5 text-sm text-content-secondary";

	return (
		<div className="flex flex-wrap items-start justify-between gap-4">
			<div
				className={
					level === "title" && !description
						? "min-w-0 flex-1"
						: "min-w-0 flex-1 basis-64"
				}
			>
				<div className="flex w-full items-center gap-2">
					<Heading
						ref={headingRef}
						tabIndex={headingRef ? -1 : undefined}
						className={headingClass}
					>
						{label}
					</Heading>
					{badge}
				</div>
				{description && (
					<p id={descriptionId} className={descriptionClass}>
						{description}
					</p>
				)}
			</div>
			{action}
		</div>
	);
};
