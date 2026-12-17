import { SecondaryText } from "./SecondaryText";

type SectionHeadingProps = {
	title: string;
	description?: React.ReactNode;
	/** The heading element; a section under a page's own heading is `h3`. */
	as?: "h2" | "h3";
};

/** The heading of a section of a foundation page, with a line under it. */
export const SectionHeading: React.FC<SectionHeadingProps> = ({
	title,
	description,
	as: Heading = "h2",
}) => {
	return (
		<div className="flex flex-col gap-1">
			<Heading className="m-0 text-base font-semibold text-content-primary">
				{title}
			</Heading>
			{description && <SecondaryText>{description}</SecondaryText>}
		</div>
	);
};
