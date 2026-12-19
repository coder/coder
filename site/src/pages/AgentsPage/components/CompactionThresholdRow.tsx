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
	beyondWindow: boolean,
) => {
	const text = `The organization override's threshold is ${pointTokens.toLocaleString("en-US")} tokens (${trigger.thresholdPercent}% of ${getModelLabel(model)}'s ${model.context_limit.toLocaleString("en-US")}-token window).`;
	if (beyondWindow) {
		return `${text} This exceeds this model's ${limit.toLocaleString("en-US")}-token window. Set a threshold below 100% to turn automatic compaction back on.`;
	}
	const percent = compactionPointAsPercent(pointTokens, limit);
	return percent === undefined
		? text
		: `${text} Chats still compact at about ${formatCompactionPercent(percent)}% of this model's window, even if you set its threshold to 100%.`;
};

const getCompactionEstimate = (row: CompactionModel, percent: number) => {
	const { trigger, overrideLoadFailed } = row;
	const contextLimit = row.model.context_limit;
	const { point, override } = bindingCompactionTrigger(
		{ contextLimit, thresholdPercent: percent },
		trigger,
	);
	const beyondWindow =
		point !== undefined && isCompactionPointBeyondWindow(point, contextLimit);

	let estimate = "";
	if (point !== undefined && !beyondWindow) {
		estimate = ` · compacts at ~${formatContextLimit(point)}`;
	} else if (percent === compactionDisabledThresholdPercent) {
		estimate = overrideLoadFailed
			? " · model threshold off"
			: " · auto-compaction off";
	}

	return { contextLimit, override, beyondWindow, estimate };
};

type CaptionProps = {
	id: string;
	row: CompactionModel;
	percent: number | null;
};

const CompactionCaption: React.FC<CaptionProps> = ({ id, row, percent }) => {
	if (percent === null) {
		return (
			<span id={id} role="alert" className="text-content-destructive">
				Enter a whole number between 0 and 100.
			</span>
		);
	}

	const { contextLimit, override, beyondWindow, estimate } =
		getCompactionEstimate(row, percent);
	return (
		<div className="flex min-h-3.5 items-center gap-1">
			<span id={id}>
				{contextLimit > 0
					? `${formatContextLimit(contextLimit)} tokens`
					: "Unknown context window"}
				{estimate}
				{override && <span className="sr-only"> (organization override)</span>}
			</span>
			{override && (
				<HelpPopover>
					<HelpPopoverIconTrigger
						size="small"
						hoverEffect={beyondWindow}
						aria-label={`Organization override for ${row.label}`}
						className={cn(!beyondWindow && "text-content-warning")}
					>
						{beyondWindow ? undefined : <TriangleAlertIcon />}
					</HelpPopoverIconTrigger>
					<HelpPopoverContent aria-label="Organization override">
						<HelpPopoverTitle>Organization override</HelpPopoverTitle>
						<HelpPopoverText>
							{overrideDescription(override, contextLimit, beyondWindow)}
						</HelpPopoverText>
					</HelpPopoverContent>
				</HelpPopover>
			)}
		</div>
	);
};

type RowProps = {
	row: CompactionModel;
	override: number | null | undefined;
	isSaving: boolean;
	/** Invalid or incomplete input cancels the draft. */
	onChange: (percent: number | null) => void;
	onPauseSave: (id: string) => () => void;
};

/** A personal threshold with the effective compaction point for this model. */
export const CompactionThresholdRow: React.FC<RowProps> = (props) => {
	const { row, override, isSaving, onChange, onPauseSave } = props;
	const defaultPercent = row.model.compression_threshold;
	const descriptionID = useId();
	const thumb = useRef<HTMLSpanElement>(null);
	const resumeSave = useRef<() => void>(undefined);
	const [dragPercent, setDragPercent] = useState<number>();
	const [input, setInput] = useState<{ invalidText?: string; delay: number }>({
		delay: 0,
	});

	const percent = dragPercent ?? override ?? defaultPercent;
	const preview = useDebouncedValue(percent, input.delay);
	const thresholdOff = preview === compactionDisabledThresholdPercent;
	const hasOverride = dragPercent === undefined && typeof override === "number";
	const showReset = preview !== defaultPercent || hasOverride;
	const invalid = Boolean(input.invalidText);

	const changeInput = (text: string) => {
		const parsed = /^\d+$/.test(text) ? parseThresholdInteger(text) : null;
		// Wait briefly when another digit could still form a valid percentage.
		const delay = /^([1-9]|10)$/.test(text) ? 600 : 0;
		setInput({ invalidText: parsed === null ? text : undefined, delay });
		onChange(parsed);
	};

	const finishInput = () => setInput({ delay: 0 });

	const startDrag = () => {
		if (!isSaving) {
			setDragPercent(percent);
			resumeSave.current = onPauseSave(row.model.id);
		}
	};

	const finishDrag = () => {
		setDragPercent(undefined);
		resumeSave.current?.();
		resumeSave.current = undefined;
	};

	// Filtering out a held slider removes it before pointerup.
	useEffect(() => () => resumeSave.current?.(), []);

	return (
		<li className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center pt-3 text-xs font-medium text-content-secondary @xl:flex @xl:pt-0">
			<ModelBadge row={row} />
			<div className="col-span-full row-start-2 min-w-0 flex-1 px-3 py-1.5 text-xs tabular-nums">
				<CompactionCaption
					id={descriptionID}
					row={row}
					percent={invalid ? null : preview}
				/>
				<Slider
					value={[preview]}
					disabled={isSaving}
					className="h-7 cursor-pointer hover:text-content-primary has-focus-visible:text-content-primary active:text-content-primary data-disabled:cursor-wait"
					trackClassName="bg-surface-quaternary"
					rangeClassName={cn(
						"rounded-full bg-current",
						thresholdOff && "hidden",
					)}
					thumbProps={{
						ref: thumb,
						"aria-label": row.label,
						"aria-valuetext": `${preview}%`,
						"aria-describedby": descriptionID,
						className:
							"border-transparent bg-current focus-visible:ring-2 focus-visible:ring-content-link focus-visible:ring-offset-2",
					}}
					onPointerDown={startDrag}
					onPointerUp={finishDrag}
					onPointerCancel={finishDrag}
					onLostPointerCapture={finishDrag}
					onValueChange={([next]) => {
						if (resumeSave.current) {
							setDragPercent(next);
						}
					}}
					onValueCommit={([next]) => onChange(next)}
				>
					<span
						aria-hidden
						style={{ left: `${defaultPercent}%` }}
						className={cn(
							"pointer-events-none absolute h-3.5 w-0.75 -translate-x-1/2 rounded-full bg-surface-quaternary ring-2 ring-surface-primary",
							!thresholdOff && preview > defaultPercent && "bg-current",
						)}
					/>
				</Slider>
				<div className="flex min-h-6 items-center whitespace-nowrap">
					<span style={{ width: `${defaultPercent}%` }} />
					<span className="flex shrink-0 items-center gap-1">
						Default
						{showReset && (
							<>
								{` (${defaultPercent}%)`}
								<Button
									variant="subtle"
									size="xs"
									className="min-h-6 min-w-6 p-0 text-content-link hover:underline"
									aria-label={`Reset ${row.label} to default (${defaultPercent}%)`}
									disabled={isSaving}
									onClick={() => {
										onChange(defaultPercent);
										thumb.current?.focus({ preventScroll: true });
									}}
								>
									Reset
								</Button>
							</>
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
					value={input.invalidText ?? percent}
					onChange={(event) => changeInput(event.target.value)}
					onKeyDown={(event) => {
						if (event.key === "Enter") {
							finishInput();
						}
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
