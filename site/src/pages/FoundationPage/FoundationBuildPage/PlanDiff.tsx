import { cva } from "class-variance-authority";
import { planDiffLines } from "./planSummary";

const diffLineVariants = cva("whitespace-pre px-4", {
	variants: {
		kind: {
			add: "bg-surface-green text-highlight-green",
			remove: "bg-surface-red text-highlight-red",
			replace: "bg-surface-red text-highlight-red",
			change: "text-content-warning",
			comment: "text-content-secondary opacity-70",
			summary: "font-semibold text-content-primary",
			plain: "text-content-secondary",
		},
	},
});

type PlanDiffProps = {
	diff: string;
};

/** Terraform's rendering of a plan, coloured by line. */
export const PlanDiff: React.FC<PlanDiffProps> = ({ diff }) => {
	return (
		<div
			role="region"
			aria-label="Plan diff"
			// oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- keyboard users scroll the diff from here.
			tabIndex={0}
			className="overflow-x-auto rounded-lg border border-solid border-border bg-surface-secondary py-3 font-mono text-sm leading-6"
		>
			<div className="w-max min-w-full">
				{planDiffLines(diff).map((line, index) => (
					<div key={index} className={diffLineVariants({ kind: line.kind })}>
						{line.text || " "}
					</div>
				))}
			</div>
		</div>
	);
};
