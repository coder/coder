import { cn } from "cn";
import {
	ArrowDownIcon,
	ArrowUpIcon,
	CheckIcon,
	ChevronDownIcon,
	ChevronRightIcon,
	Grid3x3Icon,
	ListFilterIcon,
	SparklesIcon,
} from "lucide-react";
import { Fragment, useId, useState } from "react";
import { Button } from "#/components/Button/Button";
import { Switch } from "#/components/Switch/Switch";
import { SUGGESTION_GLOW } from "./StartupAttention";
import type { AttentionItem, EvidenceLink } from "./startupTimeInsights";

type StartupSuggestionProps = {
	item: AttentionItem | undefined;
	onEvidence: (link: EvidenceLink) => void;
};

/**
 * Stands in for an ambient AI suggestion. The panel keys its state by issue,
 * so switching issues starts fresh.
 */
export const StartupSuggestion: React.FC<StartupSuggestionProps> = ({
	item,
	onEvidence,
}) => {
	const headingId = useId();
	return (
		<section
			aria-labelledby={headingId}
			className="relative flex flex-col gap-4 overflow-hidden rounded-lg border border-solid border-border-purple/40 bg-surface-secondary p-5"
			style={{
				...SUGGESTION_GLOW,
				backgroundImage:
					"radial-gradient(120% 70% at 100% 0%, hsl(var(--highlight-purple) / 0.18), transparent 60%)",
			}}
		>
			<div className="flex items-center justify-between gap-3">
				<div className="flex items-center gap-2 font-mono text-2xs font-medium uppercase tracking-[0.14em] text-highlight-purple">
					<SparklesIcon className="size-icon-xs" />
					<span id={headingId}>Suggestion</span>
				</div>
				<span className="font-mono text-xs text-content-secondary">
					Sample, fixed rules
				</span>
			</div>
			{item?.suggestion ? (
				<SuggestionBody key={item.id} item={item} onEvidence={onEvidence} />
			) : (
				<p className="m-0 text-sm text-content-secondary">
					Nothing to suggest right now. When something slows startup down, the
					fix shows up here.
				</p>
			)}
		</section>
	);
};

const evidenceIcons: Record<EvidenceLink["kind"], React.ReactNode> = {
	filter: <ListFilterIcon className="size-3" />,
	slot: <Grid3x3Icon className="size-3" />,
	section: <ArrowDownIcon className="size-3" />,
};

const SuggestionBody: React.FC<{
	item: AttentionItem;
	onEvidence: (link: EvidenceLink) => void;
}> = ({ item, onEvidence }) => {
	const suggestion = item.suggestion;
	const [chosen, setChosen] = useState<number>();
	const [showChange, setShowChange] = useState(false);
	const [guardrail, setGuardrail] = useState(false);
	const [question, setQuestion] = useState("");
	const [answer, setAnswer] = useState<string>();
	const guardrailId = useId();
	if (!suggestion) {
		return null;
	}

	return (
		<>
			<div>
				<h3 className="m-0 text-base font-medium text-content-primary">
					{suggestion.headline}
				</h3>
				<p className="m-0 mt-1 text-sm text-content-secondary">
					{suggestion.impact}
				</p>
			</div>

			<div className="flex flex-col overflow-hidden rounded-md border border-solid border-border bg-surface-primary">
				{suggestion.options.map((option, index) => (
					<div
						key={option.title}
						className={cn(
							"flex items-start gap-3 p-3",
							index > 0 && "border-0 border-t border-solid border-border",
						)}
					>
						<div className="min-w-0 flex-1">
							<div className="flex flex-wrap items-center gap-2 text-sm font-medium text-content-primary">
								{option.title}
								{option.recommended && (
									<span className="rounded-sm bg-surface-purple px-1.5 py-px text-2xs font-medium text-highlight-purple">
										Recommended
									</span>
								)}
							</div>
							<p className="m-0 mt-1 text-xs text-content-secondary">
								{option.detail}
							</p>
						</div>
						{chosen === index ? (
							<span className="inline-flex shrink-0 items-center gap-1 pt-1 text-xs text-content-success">
								<CheckIcon className="size-icon-xs" />
								Chosen
							</span>
						) : (
							<Button
								size="xs"
								variant={option.recommended ? "default" : "outline"}
								className="shrink-0"
								style={
									option.recommended
										? {
												boxShadow:
													"0 0 0 3px hsl(var(--highlight-purple) / 0.22)",
											}
										: undefined
								}
								onClick={() => setChosen(index)}
							>
								Go with this
							</Button>
						)}
					</div>
				))}
			</div>
			{chosen !== undefined && (
				<p className="m-0 rounded-md bg-surface-purple/50 px-3 py-2 text-xs text-content-secondary">
					In the product, Coder would open a draft template version with this
					change for you to review. Nothing changes in this prototype.{" "}
					<button
						type="button"
						onClick={() => setChosen(undefined)}
						className="cursor-pointer border-none bg-transparent p-0 text-xs text-content-primary underline underline-offset-4"
					>
						Undo
					</button>
				</p>
			)}

			<dl className="m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs">
				{suggestion.facts.map((fact) => (
					<Fragment key={fact.label}>
						<dt className="font-medium text-content-primary">{fact.label}</dt>
						<dd className="m-0 text-content-secondary">{fact.value}</dd>
					</Fragment>
				))}
			</dl>

			<div>
				<button
					type="button"
					aria-expanded={showChange}
					onClick={() => setShowChange((value) => !value)}
					className="flex cursor-pointer items-center gap-1.5 border-none bg-transparent p-0 text-xs text-content-primary"
				>
					{showChange ? (
						<ChevronDownIcon className="size-icon-xs" />
					) : (
						<ChevronRightIcon className="size-icon-xs" />
					)}
					{showChange ? "Hide the change" : "Show the change"}
					<span className="font-mono text-2xs text-content-secondary">
						{suggestion.change.file}
					</span>
				</button>
				{showChange && (
					<pre className="m-0 mt-2 overflow-x-auto rounded-md border border-solid border-border bg-surface-primary py-2 font-mono text-2xs leading-5">
						{suggestion.change.lines.map((line) => (
							<div
								key={`${line.kind}:${line.text}`}
								className={cn(
									"px-3",
									line.kind === "add" && "bg-surface-git-added text-git-added",
									line.kind === "remove" &&
										"bg-surface-git-deleted text-git-deleted",
									line.kind === "context" && "text-content-secondary",
								)}
							>
								{line.kind === "add"
									? "+ "
									: line.kind === "remove"
										? "- "
										: "  "}
								{line.text}
							</div>
						))}
					</pre>
				)}
			</div>

			<div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-content-secondary">
				Based on
				{suggestion.basedOn.map((link) => (
					<button
						key={link.label}
						type="button"
						onClick={() => onEvidence(link)}
						className="inline-flex cursor-pointer items-center gap-1 border-none bg-transparent p-0 text-xs text-content-primary underline decoration-content-disabled underline-offset-4 hover:decoration-content-primary"
					>
						{evidenceIcons[link.kind]}
						{link.label}
					</button>
				))}
			</div>

			<div className="flex items-start gap-2.5 border-0 border-t border-solid border-border pt-4">
				<Switch
					id={guardrailId}
					checked={guardrail}
					onCheckedChange={setGuardrail}
				/>
				<label
					htmlFor={guardrailId}
					className="cursor-pointer text-xs text-content-secondary"
				>
					<span className="font-medium text-content-primary">
						Keep it fixed.
					</span>{" "}
					{suggestion.guardrail}
				</label>
			</div>

			<form
				onSubmit={(event) => {
					event.preventDefault();
					if (question.trim()) {
						setAnswer(
							"In the product, Coder would answer from these same start records. This prototype doesn't have AI connected, so try the links above instead.",
						);
						setQuestion("");
					}
				}}
			>
				<div className="flex items-center gap-2 rounded-md border border-solid border-border bg-surface-primary py-1 pl-3 pr-1 focus-within:border-border-purple/60">
					<input
						aria-label="Ask about these startup times"
						placeholder="Ask me a question, or tell me what to do instead…"
						value={question}
						onChange={(event) => setQuestion(event.target.value)}
						className="min-w-0 flex-1 border-none bg-transparent py-1 text-xs text-content-primary outline-none placeholder:text-content-secondary"
					/>
					<Button type="submit" size="icon" variant="subtle" aria-label="Ask">
						<ArrowUpIcon />
					</Button>
				</div>
				{answer && (
					<p className="m-0 mt-2 text-xs text-content-secondary">{answer}</p>
				)}
			</form>
		</>
	);
};
