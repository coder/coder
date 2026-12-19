import { cn } from "cn";
import { TriangleAlertIcon } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	HelpPopover,
	HelpPopoverContent,
	HelpPopoverIconTrigger,
	HelpPopoverText,
	HelpPopoverTitle,
} from "#/components/HelpPopover/HelpPopover";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Slider } from "#/components/Slider/Slider";
import { Spinner } from "#/components/Spinner/Spinner";
import { useDebouncedValue } from "#/hooks/debounce";
import { formatContextLimit } from "#/modules/aiModels/ModelSelector";
import { parseThresholdInteger } from "#/modules/aiModels/modelConfigFormLogic";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import {
	bindingCompactionTrigger,
	compactionDisabledThresholdPercent,
	compactionPointAsPercent,
	formatCompactionPercent,
	isCompactionPointBeyondWindow,
	type OrganizationCompactionTrigger,
} from "../utils/compactionTriggers";
import { getModelLabel } from "../utils/modelOptions";
import type { CompactionModel } from "./compactionModels";

type ModelBadgeProps = { row: CompactionModel };

const ModelBadge: React.FC<ModelBadgeProps> = ({ row }) => {
	const { name, detail, showDetail, orgName, multiOrg } = row;
	return (
		<>
			<div className="min-w-0 px-3 @xl:w-46 @xl:shrink-0">
				<Badge className="max-w-full" title={`${detail} ${name}`}>
					<span className="flex size-4 shrink-0 items-center justify-center">
						<ProviderIcon
							provider={row.provider}
							icon={row.icon}
							className="size-3/5 text-content-secondary"
						/>
					</span>
					{!showDetail && <span className="sr-only">{detail}</span>}
					<span className="truncate">{name}</span>
				</Badge>
				{showDetail && (
					<span className="mt-1 block wrap-anywhere">{detail}</span>
				)}
				{multiOrg && (
					<span className="mt-1 block truncate text-xs @xl:hidden">
						{orgName}
					</span>
				)}
			</div>
			{multiOrg && (
				<div
					title={orgName}
					className="flex min-w-0 items-center gap-2 @xl:w-37 @xl:shrink-0 @xl:px-3"
				>
					<Avatar size="sm" fallback={orgName} src={row.organization?.icon} />
					<span className="hidden truncate @xl:block">{orgName}</span>
				</div>
			)}
		</>
	);
};

const overrideDescription = (
	{ model, pointTokens, trigger }: OrganizationCompactionTrigger,
	limit: number,
	beyond: boolean,
) => {
	const text = `The organization override's threshold is ${pointTokens.toLocaleString("en-US")} tokens (${trigger.thresholdPercent}% of ${getModelLabel(model)}'s ${model.context_limit.toLocaleString("en-US")}-token window).`;
	if (beyond) {
		return `${text} This exceeds this model's ${limit.toLocaleString("en-US")}-token window. Set a threshold below 100% to turn automatic compaction back on.`;
	}
	const percent = compactionPointAsPercent(pointTokens, limit);
	return percent === undefined
		? text
		: `${text} Chats still compact at about ${formatCompactionPercent(percent)}% of this model's window, even if you set its threshold to 100%.`;
};

const compactionEstimate = (
	point: number | undefined,
	beyond: boolean,
	thresholdPercent: number,
	overrideLoadFailed: boolean,
) => {
	if (!beyond && point !== undefined) {
		return ` · compacts at ~${formatContextLimit(point)}`;
	}
	if (thresholdPercent !== compactionDisabledThresholdPercent) return "";
	return overrideLoadFailed
		? " · model threshold off"
		: " · auto-compaction off";
};

type CaptionProps = {
	id: string;
	row: CompactionModel;
	value: number | null;
};

const CompactionCaption: React.FC<CaptionProps> = ({ id, row, value }) => {
	if (value === null) {
		return (
			<span id={id} role="alert" className="text-content-destructive">
				Enter a whole number between 0 and 100.
			</span>
		);
	}
	const { label, trigger, overrideLoadFailed } = row;
	const contextLimit = row.model.context_limit;
	const { point, override } = bindingCompactionTrigger(
		{ contextLimit, thresholdPercent: value },
		trigger,
	);
	const beyond =
		point !== undefined && isCompactionPointBeyondWindow(point, contextLimit);
	return (
		<div className="flex min-h-3.5 items-center gap-1">
			<span id={id}>
				{contextLimit > 0
					? `${formatContextLimit(contextLimit)} tokens`
					: "Unknown context window"}
				{compactionEstimate(point, beyond, value, overrideLoadFailed)}
				{override && <span className="sr-only"> (organization override)</span>}
			</span>
			{override && (
				<HelpPopover>
					<HelpPopoverIconTrigger
						size="small"
						hoverEffect={beyond}
						aria-label={`Organization override for ${label}`}
						className={cn(!beyond && "text-content-warning")}
					>
						{beyond ? undefined : <TriangleAlertIcon />}
					</HelpPopoverIconTrigger>
					<HelpPopoverContent aria-label="Organization override">
						<HelpPopoverTitle>Organization override</HelpPopoverTitle>
						<HelpPopoverText>
							{overrideDescription(override, contextLimit, beyond)}
						</HelpPopoverText>
					</HelpPopoverContent>
				</HelpPopover>
			)}
		</div>
	);
};

/** A null value resets the model to its default threshold. */
export type ThresholdChange = { name: string; value: number | null };

type RowProps = {
	row: CompactionModel;
	override: number | null | undefined;
	isSaving: boolean;
	/** An incomplete entry cancels the draft with undefined. */
	onChange: (id: string, change: ThresholdChange | undefined) => void;
	onPause: (id: string) => () => void;
};

const thresholdState = (props: RowProps, drag: number | undefined) => {
	const { row, override, onChange } = props;
	const { id, compression_threshold: defaultPercent } = row.model;
	return {
		percent: drag ?? override ?? defaultPercent,
		hasOverride: drag === undefined && typeof override === "number",
		update: (percent: number | null) => {
			if (percent === null) return onChange(id, undefined);
			onChange(id, {
				name: row.target,
				value: percent === defaultPercent ? null : percent,
			});
		},
	};
};

/** A personal threshold with the effective compaction point for this model. */
export const CompactionThresholdRow: React.FC<RowProps> = (props) => {
	const { row, isSaving, onPause } = props;
	const { id, compression_threshold: defaultPercent } = row.model;
	const descriptionID = useId();
	const thumb = useRef<HTMLSpanElement>(null);
	const [drag, setDrag] = useState<number>();
	const [input, setInput] = useState<{ text?: string; delay: number }>({
		delay: 0,
	});
	const { percent, hasOverride, update } = thresholdState(props, drag);
	const invalid = Boolean(input.text);
	const value = useDebouncedValue(percent, input.delay);
	const off = value === compactionDisabledThresholdPercent;
	const showReset = value !== defaultPercent || hasOverride;
	const finishInput = () => setInput({ delay: 0 });
	const resumeSave = useRef<(() => void) | undefined>(undefined);
	const finishDrag = () => {
		setDrag(undefined);
		resumeSave.current?.();
		resumeSave.current = undefined;
	};
	// Filtering out a held slider removes it before pointerup.
	useEffect(() => () => resumeSave.current?.(), []);
	return (
		<li
			className={cn(
				"grid grid-cols-[minmax(0,1fr)_auto_auto] items-center pt-3 text-xs font-medium text-content-secondary",
				"@xl:flex @xl:pt-0",
			)}
		>
			<ModelBadge row={row} />
			<div className="col-span-full row-start-2 min-w-0 flex-1 px-3 py-1.5 text-xs tabular-nums">
				<CompactionCaption
					id={descriptionID}
					row={row}
					value={invalid ? null : value}
				/>
				<Slider
					value={[value]}
					disabled={isSaving}
					className={cn(
						"h-7 cursor-pointer data-disabled:cursor-wait",
						"hover:text-content-primary has-focus-visible:text-content-primary active:text-content-primary",
					)}
					trackClassName="bg-surface-quaternary"
					rangeClassName={cn("rounded-full bg-current", off && "hidden")}
					thumbProps={{
						ref: thumb,
						"aria-label": row.label,
						"aria-valuetext": `${value}%`,
						"aria-describedby": descriptionID,
						className:
							"border-transparent bg-current focus-visible:ring-2 focus-visible:ring-content-link focus-visible:ring-offset-2",
					}}
					onPointerDown={() => {
						if (isSaving) return;
						setDrag(percent);
						resumeSave.current = onPause(id);
					}}
					onPointerUp={finishDrag}
					onPointerCancel={finishDrag}
					onLostPointerCapture={finishDrag}
					onValueChange={([next]) =>
						setDrag((current) => (current === undefined ? undefined : next))
					}
					onValueCommit={([next]) => update(next)}
				>
					<span
						aria-hidden
						style={{ left: `${defaultPercent}%` }}
						className={cn(
							"pointer-events-none absolute h-3.5 w-0.75 -translate-x-1/2 rounded-full ring-2 ring-surface-primary",
							!off && value > defaultPercent
								? "bg-current"
								: "bg-surface-quaternary",
						)}
					/>
				</Slider>
				<div className="flex min-h-6 items-center whitespace-nowrap">
					<span style={{ width: `${defaultPercent}%` }} />
					<span className="flex shrink-0 items-center gap-1">
						{showReset ? `Default (${defaultPercent}%)` : "Default"}
						{showReset && (
							<Button
								variant="subtle"
								size="xs"
								className="min-h-6 min-w-6 p-0 text-content-link hover:underline"
								aria-label={`Reset ${row.label} to default (${defaultPercent}%)`}
								disabled={isSaving}
								onClick={() => {
									update(defaultPercent);
									thumb.current?.focus({ preventScroll: true });
								}}
							>
								Reset
							</Button>
						)}
					</span>
				</div>
			</div>
			<InputGroup className="col-start-3 row-start-1 mx-3 h-7 w-16 shrink-0">
				<InputGroupInput
					aria-label={`${row.label}, percent`}
					aria-invalid={invalid}
					aria-describedby={descriptionID}
					inputMode="numeric"
					autoComplete="off"
					readOnly={isSaving}
					className="h-full min-w-0 pl-2 text-xs tabular-nums text-content-primary"
					value={input.text ?? percent}
					onChange={(event) => {
						const raw = event.target.value;
						const percent = /^\d+$/.test(raw)
							? parseThresholdInteger(raw)
							: null;
						setInput({
							text: percent === null ? raw : undefined,
							// Briefly delay the preview for prefixes of longer percentages.
							delay: /^([1-9]|10)$/.test(raw) ? 600 : 0,
						});
						update(percent);
					}}
					onKeyDown={(event) => {
						if (event.key === "Enter") finishInput();
					}}
					onBlur={finishInput}
				/>
				<InputGroupAddon align="inline-end" className="text-xs">
					<Spinner loading={isSaving} size="sm" label={`Saving ${row.label}`}>
						<span aria-hidden>%</span>
					</Spinner>
				</InputGroupAddon>
			</InputGroup>
		</li>
	);
};
