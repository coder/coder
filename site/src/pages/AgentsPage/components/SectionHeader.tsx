export type SectionHeaderLevel = "title" | "page" | "section";

type SectionHeaderProps = {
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
	level = "page",
}) => {
	const Heading = level === "title" ? "h1" : level === "section" ? "h3" : "h2";
	const headingClass =
		level === "title"
			? "m-0 text-2xl font-semibold text-content-primary"
			: level === "section"
				? "m-0 text-sm font-medium text-content-primary"
				: "m-0 text-lg font-medium text-content-primary";
	const descriptionClass =
		level === "section"
			? "m-0 mt-0.5 text-xs text-content-secondary"
			: "m-0 mt-0.5 text-sm text-content-secondary";

	return (
		<div className="flex flex-wrap items-start justify-between gap-4">
			<div className="min-w-0 flex-1 basis-64">
				<div className="flex w-full items-center gap-2">
					<Heading className={headingClass}>{label}</Heading>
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
