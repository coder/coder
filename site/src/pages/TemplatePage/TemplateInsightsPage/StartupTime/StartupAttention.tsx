import { cn } from "cn";
import {
	CircleAlertIcon,
	CircleCheckIcon,
	CircleXIcon,
	SparklesIcon,
} from "lucide-react";
import { useId } from "react";
import { Button } from "#/components/Button/Button";
import { Chip, Eyebrow, GlanceCard } from "./StartupTimeParts";
import type {
	AttentionItem,
	EvidenceLink,
	IssueId,
} from "./startupTimeInsights";

/** Soft purple outline and glow that marks Coder's suggestions. */
export const SUGGESTION_GLOW: React.CSSProperties = {
	boxShadow:
		"0 0 0 1px hsl(var(--border-purple) / 0.35), 0 0 44px -8px hsl(var(--highlight-purple) / 0.6)",
};

type StartupAttentionProps = {
	items: readonly AttentionItem[];
	selected: IssueId | undefined;
	onSelect: (id: IssueId) => void;
	onEvidence: (link: EvidenceLink) => void;
};

export const StartupAttention: React.FC<StartupAttentionProps> = ({
	items,
	selected,
	onSelect,
	onEvidence,
}) => {
	const headingId = useId();
	return (
		<section aria-labelledby={headingId} className="flex flex-col gap-3">
			<div className="flex items-center gap-2">
				<Eyebrow>
					<span id={headingId}>Needs your attention</span>
				</Eyebrow>
				{items.length > 0 && (
					<span className="rounded-sm bg-surface-tertiary px-1.5 font-mono text-2xs text-content-secondary">
						{items.length}
					</span>
				)}
			</div>
			{items.length === 0 ? (
				<GlanceCard className="flex items-center gap-3 text-sm text-content-secondary">
					<CircleCheckIcon className="size-icon-sm text-content-success" />
					Nothing needs you right now. Startup times look steady.
				</GlanceCard>
			) : (
				<div className="grid grid-cols-1 gap-3 md:grid-cols-2">
					{items.map((item) => (
						<AttentionCard
							key={item.id}
							item={item}
							selected={selected === item.id}
							onSelect={() => onSelect(item.id)}
							onEvidence={onEvidence}
						/>
					))}
				</div>
			)}
		</section>
	);
};

const AttentionCard: React.FC<{
	item: AttentionItem;
	selected: boolean;
	onSelect: () => void;
	onEvidence: (link: EvidenceLink) => void;
}> = ({ item, selected, onSelect, onEvidence }) => (
	<div
		className={cn(
			"flex flex-col gap-3 rounded-lg border border-solid bg-surface-secondary p-4 transition-shadow",
			selected ? "border-border-purple/50" : "border-border",
		)}
		style={selected ? SUGGESTION_GLOW : undefined}
	>
		<div className="flex items-start gap-2.5">
			{item.tone === "error" ? (
				<CircleXIcon className="mt-0.5 size-icon-sm shrink-0 text-content-destructive" />
			) : (
				<CircleAlertIcon className="mt-0.5 size-icon-sm shrink-0 text-content-warning" />
			)}
			<div className="min-w-0 flex-1">
				<div className="flex items-start justify-between gap-3">
					<div className="text-sm font-medium text-content-primary">
						{item.title}
					</div>
					<span className="shrink-0 pt-0.5 font-mono text-xs text-content-secondary">
						{item.when}
					</span>
				</div>
				<p className="m-0 mt-1 text-xs text-content-secondary">{item.detail}</p>
			</div>
		</div>
		<div className="flex flex-wrap gap-1.5 pl-6.5">
			{item.chips.map((chip) => (
				<Chip key={chip} tone={item.tone === "error" ? "error" : undefined}>
					{chip}
				</Chip>
			))}
		</div>
		<div className="mt-auto flex items-center justify-between gap-3 pl-6.5">
			<button
				type="button"
				onClick={() => onEvidence(item.link)}
				className="cursor-pointer border-none bg-transparent p-0 text-xs text-content-secondary underline decoration-content-disabled underline-offset-4 hover:text-content-primary hover:decoration-content-primary"
			>
				{item.link.label}
			</button>
			{item.suggestion && (
				<Button
					size="sm"
					variant={selected ? "outline" : "default"}
					aria-pressed={selected}
					onClick={onSelect}
				>
					<SparklesIcon />
					{selected ? "Showing fix" : "Suggest a fix"}
				</Button>
			)}
		</div>
	</div>
);
