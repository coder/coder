import { cn } from "cn";
import { TriangleAlertIcon } from "lucide-react";
import { useEffect, useEffectEvent, useId, useRef, useState } from "react";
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
import { useDebouncedFunction } from "#/hooks/debounce";
import { useWarnBeforeUnload } from "#/hooks/useWarnBeforeUnload";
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
	const { name, detail, showDetail, orgLabel, multiOrg } = row;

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
						{orgLabel}
					</span>
				)}
			</div>
			{multiOrg && (
				<div
					title={orgLabel}
					className="flex min-w-0 items-center gap-2 @xl:w-37 @xl:shrink-0 @xl:px-3"
				>
					<Avatar size="sm" fallback={orgLabel} src={row.organization?.icon} />
					<span className="hidden truncate @xl:block">{orgLabel}</span>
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
	const text = `The threshold is ${pointTokens.toLocaleString("en-US")} tokens (${trigger.thresholdPercent}% of ${getModelLabel(model)}'s ${model.context_limit.toLocaleString("en-US")}-token window).`;
	if (beyondWindow) {
		return `${text} This exceeds this model's ${limit.toLocaleString("en-US")}-token window. Set a threshold below 100% to turn automatic compaction back on.`;
	}
	const percent = compactionPointAsPercent(pointTokens, limit);
	return percent === undefined
		? text
		: `${text} That's about ${formatCompactionPercent(percent)}% of this window, even if you set your model threshold to 100%.`;
};

const getCompactionEstimate = (row: CompactionModel, percent: number) => {
	const contextLimit = row.model.context_limit;
	const { trigger, isPending, error } = row.organization ?? {};
	const modelTrigger = { contextLimit, thresholdPercent: percent };
	const { point, override } = bindingCompactionTrigger(modelTrigger, trigger);
	const beyondWindow =
		point !== undefined && isCompactionPointBeyondWindow(point, contextLimit);

	let estimate = "";
	let offMessage = "";
	if (isPending) {
		estimate = " · loading compaction estimate…";
	} else if (point !== undefined && !beyondWindow) {
		estimate = ` · compacts at ~${formatContextLimit(point)}`;
	} else if (percent === compactionDisabledThresholdPercent) {
		offMessage = error ? " · model threshold off" : " · auto-compaction off";
	}
	return { contextLimit, estimate, offMessage, override, beyondWindow };
};

type CaptionProps = {
	id: string;
	row: CompactionModel;
	inputValue: number | string;
};

const CompactionCaption: React.FC<CaptionProps> = ({ id, row, inputValue }) => {
	if (typeof inputValue === "string") {
		return (
			<span id={id} role="alert" className="text-content-destructive">
				Enter a whole number between 0 and 100.
			</span>
		);
	}

	const { contextLimit, estimate, offMessage, override, beyondWindow } =
		getCompactionEstimate(row, inputValue);
	return (
		<div className="flex min-h-3.5 items-center gap-1">
			<span id={id}>
				{contextLimit > 0
					? `${formatContextLimit(contextLimit)} tokens`
					: "Unknown context window"}
				{estimate}
				<span aria-live="polite">{offMessage}</span>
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
						<HelpPopoverTitle aria-level={3}>
							Organization override
						</HelpPopoverTitle>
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
	onValidDraftChange?: (hasValidDraft: boolean) => void;
	onSave: (percent: number | null) => void;
};

const getThresholdDraft = (
	{ row, override }: RowProps,
	input: number | string | undefined,
	dragPercent: number | undefined,
) => {
	const defaultPercent = row.model.compression_threshold;
	const current = override ?? defaultPercent;
	const typed = typeof input === "number" ? input : undefined;
	const percent = dragPercent ?? typed ?? current;
	const inputValue = typeof input === "string" ? input : percent;
	const dirty = typed !== undefined && typed !== current;
	const showReset = percent !== defaultPercent || typeof override === "number";
	return { defaultPercent, percent, typed, inputValue, dirty, showReset };
};

/** A personal threshold with the effective compaction point for this model. */
export const CompactionThresholdRow: React.FC<RowProps> = (props) => {
	const { row, isSaving, onValidDraftChange, onSave } = props;
	const captionID = useId();
	const thumb = useRef<HTMLSpanElement>(null);
	const [dragPercent, setDragPercent] = useState<number>();
	const [input, setInput] = useState<number | string>();
	const draft = getThresholdDraft(props, input, dragPercent);
	const { defaultPercent, percent, inputValue, showReset } = draft;
	const invalid = typeof inputValue === "string";
	const thresholdOff = percent === compactionDisabledThresholdPercent;
	useWarnBeforeUnload(draft.dirty);

	// The timer and unmount can run before React renders the cleared input.
	const inputPending = useRef(false);
	const save = (value?: number) => {
		const next = value ?? (inputPending.current ? draft.typed : undefined);
		inputPending.current = false;
		if (next !== undefined) onSave(next === defaultPercent ? null : next);
	};
	const { debounced: scheduleInput, cancelDebounce } = useDebouncedFunction(
		() => {
			save();
			setInput(undefined);
		},
		1500,
	);

	// A row can disappear on filter, pagination or Back without a blur event.
	const flushOnUnmount = useEffectEvent(() => {
		cancelDebounce();
		save();
	});
	useEffect(() => () => flushOnUnmount(), []);

	const changeInput = (text: string) => {
		const value = /^\d+$/.test(text) ? parseThresholdInteger(text) : null;
		setInput(value ?? text);
		inputPending.current = value !== null;
		onValidDraftChange?.(value !== null);
		if (value === null) cancelDebounce();
		else scheduleInput();
	};

	const commit = (value?: number) => {
		cancelDebounce();
		setInput(undefined);
		save(value);
	};

	const reset = () => {
		if (isSaving) return;
		commit(defaultPercent);
		thumb.current?.focus({ preventScroll: true });
	};

	const finishDrag = () => {
		setDragPercent(undefined);
		// Radix won't commit an unchanged or canceled drag.
		if (inputPending.current) scheduleInput();
	};

	return (
		<div
			className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center pt-3 text-xs font-medium text-content-secondary @xl:flex @xl:pt-0"
			onBlur={(event) => {
				if (!event.currentTarget.contains(event.relatedTarget)) commit();
			}}
		>
			<ModelBadge row={row} />
			<div className="col-span-full row-start-2 min-w-0 flex-1 px-3 pt-2.5 pb-1 text-2xs tabular-nums">
				<CompactionCaption id={captionID} row={row} inputValue={inputValue} />
				<Slider
					value={[percent]}
					disabled={isSaving}
					className="h-6 cursor-pointer hover:text-content-primary has-focus-visible:text-content-primary active:text-content-primary data-disabled:cursor-wait"
					trackClassName="bg-surface-quaternary outline-1 -outline-offset-1 outline-content-secondary/60"
					rangeClassName={thresholdOff ? "hidden" : "rounded-full bg-current"}
					thumbProps={() => ({
						ref: thumb,
						// Radix removes tabIndex when disabled, which blurs a focused thumb.
						tabIndex: isSaving ? -1 : 0,
						"aria-disabled": isSaving,
						"aria-label": row.label,
						"aria-valuetext": `${percent}%`,
						"aria-describedby": captionID,
						className: cn(
							"border-transparent bg-current shadow-none focus-visible:ring-2 focus-visible:ring-content-link focus-visible:ring-offset-2",
							thresholdOff && "border-content-secondary bg-surface-quaternary",
						),
					})}
					onPointerDown={(event) => {
						if (isSaving) return event.preventDefault();
						cancelDebounce();
						setDragPercent(percent);
					}}
					onPointerUp={finishDrag}
					onPointerCancel={finishDrag}
					onLostPointerCapture={finishDrag}
					onValueChange={([next]) => {
						setDragPercent((current) =>
							current === undefined ? undefined : next,
						);
					}}
					onValueCommit={([next]) => commit(next)}
				>
					{percent !== defaultPercent && (
						<span
							aria-hidden
							style={{ left: `${defaultPercent}%` }}
							className={cn(
								"pointer-events-none absolute h-3.5 w-0.75 -translate-x-1/2 rounded-full ring-2 ring-surface-primary",
								percent > defaultPercent && !thresholdOff
									? "bg-current"
									: "bg-surface-quaternary",
							)}
						/>
					)}
				</Slider>
				<div className="flex min-h-6 items-center whitespace-nowrap">
					<span style={{ width: `${defaultPercent}%` }} />
					<span className="flex shrink-0 items-center gap-1">
						Default{showReset && ` (${defaultPercent}%)`}
						{showReset && (
							<Button
								variant="subtle"
								size="xs"
								className="min-h-6 min-w-6 p-0 text-content-link hover:underline"
								aria-label={`Reset ${row.label} to default (${defaultPercent}%)`}
								aria-disabled={isSaving}
								onClick={reset}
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
					aria-describedby={captionID}
					inputMode="numeric"
					autoComplete="off"
					readOnly={isSaving}
					className="h-full min-w-0 pl-2 text-xs tabular-nums text-content-primary md:text-xs"
					value={inputValue}
					onChange={(event) => changeInput(event.target.value)}
					onKeyDown={(event) => {
						if (event.key === "Enter") commit();
					}}
					onBlur={() => {
						if (invalid) setInput(undefined);
					}}
				/>
				<InputGroupAddon align="inline-end" className="text-xs">
					<Spinner loading={isSaving} size="sm" label={`Saving ${row.label}`}>
						<span aria-hidden>%</span>
					</Spinner>
				</InputGroupAddon>
			</InputGroup>
		</div>
	);
};
