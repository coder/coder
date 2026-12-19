import { cn } from "cn";
import { TriangleAlertIcon } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import type { ChatModel, Organization } from "#/api/typesGenerated";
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
import { formatContextLimit } from "#/modules/aiModels/ModelSelector";
import { parseThresholdInteger } from "#/modules/aiModels/modelConfigFormLogic";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import {
	bindingCompactionTriggerPoint,
	bindingCompactionTriggerSource,
	type CompactionTrigger,
	compactionDisabledThresholdPercent,
	compactionPointAsPercent,
	formatCompactionPercent,
	isCompactionPointBeyondWindow,
	type OrganizationCompactionTrigger,
} from "../utils/compactionTriggers";
import { getModelLabel, type ProviderInfo } from "../utils/modelOptions";

type CompactionThresholdRowProps = {
	model: ChatModel;
	provider: ProviderInfo | undefined;
	detail: string;
	organization: Organization | undefined;
	organizationName: string;
	showOrganization: boolean;
	showDetail: boolean;
	organizationTrigger: OrganizationCompactionTrigger | undefined;
	organizationOverrideNotLoaded: boolean;
	threshold: number;
	hasOverride: boolean;
	saving: boolean;
	pauseSave: ((modelId: string) => () => void) | undefined;
	onChange: (percent: number | undefined) => void;
};

type CompactionCaptionProps = Pick<
	CompactionThresholdRowProps,
	| "model"
	| "organizationTrigger"
	| "organizationOverrideNotLoaded"
	| "threshold"
> & { id: string; label: string };

const CompactionCaption: React.FC<CompactionCaptionProps> = ({
	id,
	label,
	model,
	threshold,
	organizationTrigger,
	organizationOverrideNotLoaded,
}) => {
	const contextLimit = model.context_limit;
	const chat: CompactionTrigger = { contextLimit, thresholdPercent: threshold };
	const organizationOverride =
		organizationTrigger &&
		bindingCompactionTriggerSource(chat, organizationTrigger.trigger) ===
			"organization"
			? organizationTrigger
			: undefined;
	const point =
		organizationOverride?.pointTokens ??
		bindingCompactionTriggerPoint(chat, undefined);
	const beyondWindow =
		point !== undefined && isCompactionPointBeyondWindow(point, contextLimit);
	let estimate = "";
	if (point !== undefined && !beyondWindow) {
		estimate = `compacts at ~${formatContextLimit(point)}`;
	} else if (threshold === compactionDisabledThresholdPercent) {
		estimate = organizationOverrideNotLoaded
			? "model threshold off"
			: "auto-compaction off";
	}
	const percent =
		organizationOverride &&
		compactionPointAsPercent(organizationOverride.pointTokens, contextLimit);
	return (
		<div className="flex min-h-3.5 items-center gap-1">
			<span id={id}>
				{contextLimit > 0
					? `${formatContextLimit(contextLimit)} tokens`
					: "Unknown context window"}
				{estimate && ` · ${estimate}`}
				{organizationOverride && (
					<span className="sr-only"> (organization override)</span>
				)}
			</span>
			{organizationOverride && (
				<HelpPopover>
					<HelpPopoverIconTrigger
						size="small"
						hoverEffect={beyondWindow}
						aria-label={`Organization override for ${label}`}
						className={cn(!beyondWindow && "text-content-warning")}
					>
						{beyondWindow ? undefined : <TriangleAlertIcon />}
					</HelpPopoverIconTrigger>
					<HelpPopoverContent>
						<HelpPopoverTitle>Organization override</HelpPopoverTitle>
						<HelpPopoverText>
							The organization override&apos;s threshold is{" "}
							{organizationOverride.pointTokens.toLocaleString("en-US")} tokens
							({organizationOverride.trigger.thresholdPercent}% of{" "}
							{getModelLabel(organizationOverride.model)}&apos;s{" "}
							{organizationOverride.model.context_limit.toLocaleString("en-US")}
							-token window).
							{beyondWindow &&
								` This exceeds this model's ${contextLimit.toLocaleString("en-US")}-token window. Set a threshold below 100% to turn automatic compaction back on.`}
							{!beyondWindow &&
								percent !== undefined &&
								` Chats still compact at about ${formatCompactionPercent(percent)}% of this model's window, even if you set its threshold to 100%.`}
						</HelpPopoverText>
					</HelpPopoverContent>
				</HelpPopover>
			)}
		</div>
	);
};

/** A model's personal threshold and its effective compaction point. */
export const CompactionThresholdRow: React.FC<CompactionThresholdRowProps> = ({
	model,
	provider,
	detail,
	organization,
	organizationName,
	showOrganization,
	showDetail,
	organizationTrigger,
	organizationOverrideNotLoaded,
	threshold,
	hasOverride,
	saving,
	pauseSave,
	onChange,
}) => {
	const captionID = useId();
	const errorID = useId();
	const thumbRef = useRef<HTMLSpanElement>(null);
	const [dragValue, setDragValue] = useState<number | null>(null);
	const dragging = dragValue !== null;
	// Radix doesn't commit unchanged drags. Resume the timer even if the row unmounts.
	useEffect(() => {
		if (dragging) {
			return pauseSave?.(model.id);
		}
	}, [dragging, model.id, pauseSave]);
	const finishDrag = () => setDragValue(null);
	const [input, setInput] = useState<string>();
	const invalid = Boolean(input);
	const [heldValue, setHeldValue] = useState<number>();
	const { debounced: releaseValue, cancelDebounce } = useDebouncedFunction(
		() => setHeldValue(undefined),
		600,
	);
	useEffect(() => cancelDebounce, [cancelDebounce]);
	const finishInput = () => {
		cancelDebounce();
		setInput(undefined);
		setHeldValue(undefined);
	};
	const value = dragValue ?? heldValue ?? threshold;
	const off = value === compactionDisabledThresholdPercent;
	const defaultPercent = model.compression_threshold;
	const showReset =
		value !== defaultPercent || (dragValue === null && hasOverride);
	const name = getModelLabel(model);
	const label = `${name} compaction threshold for ${organizationName} (${detail})`;
	return (
		<li
			className={cn(
				"grid grid-cols-[minmax(0,1fr)_auto_auto] items-center pt-3 text-xs font-medium text-content-secondary",
				"@xl:flex @xl:pt-0",
			)}
		>
			<div className="min-w-0 px-3 @xl:w-46 @xl:shrink-0">
				<Badge className="max-w-full" title={`${detail} ${name}`}>
					<span className="flex size-4 shrink-0 items-center justify-center">
						<ProviderIcon
							provider={provider?.provider ?? ""}
							icon={provider?.icon}
							className="size-3/5 text-content-secondary"
						/>
					</span>
					{!showDetail && <span className="sr-only">{detail}</span>}
					<span className="truncate">{name}</span>
				</Badge>
				{showDetail && (
					<span className="mt-1 block wrap-anywhere">{detail}</span>
				)}
				{showOrganization && (
					<span className="mt-1 block truncate text-xs @xl:hidden">
						{organizationName}
					</span>
				)}
			</div>
			{showOrganization && (
				<div
					title={organizationName}
					className="flex min-w-0 items-center gap-2 @xl:w-37 @xl:shrink-0 @xl:px-3"
				>
					<Avatar
						size="sm"
						fallback={organizationName}
						src={organization?.icon}
					/>
					<span className="hidden truncate @xl:block">{organizationName}</span>
				</div>
			)}
			<div className="col-span-full row-start-2 min-w-0 flex-1 px-3 py-1.5 text-xs tabular-nums">
				{invalid ? (
					<span id={errorID} role="alert" className="text-content-destructive">
						Enter a whole number between 0 and 100.
					</span>
				) : (
					<CompactionCaption
						id={captionID}
						label={label}
						model={model}
						threshold={value}
						organizationTrigger={organizationTrigger}
						organizationOverrideNotLoaded={organizationOverrideNotLoaded}
					/>
				)}
				<Slider
					value={[value]}
					disabled={saving}
					className={cn(
						"h-7 cursor-pointer data-disabled:cursor-wait",
						"hover:text-content-primary has-focus-visible:text-content-primary active:text-content-primary",
					)}
					trackClassName="bg-surface-quaternary"
					rangeClassName={cn("rounded-full bg-current", off && "hidden")}
					thumbProps={{
						ref: thumbRef,
						"aria-label": label,
						"aria-valuetext": `${value}%`,
						"aria-describedby": invalid ? undefined : captionID,
						className:
							"border-transparent bg-current focus-visible:ring-2 focus-visible:ring-content-link focus-visible:ring-offset-2",
					}}
					onPointerDown={() => {
						if (!saving) {
							setDragValue(threshold);
						}
					}}
					onPointerUp={finishDrag}
					onPointerCancel={finishDrag}
					onLostPointerCapture={finishDrag}
					onValueChange={([next]) =>
						setDragValue((drag) => (drag === null ? null : next))
					}
					onValueCommit={([next]) => onChange(next)}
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
								aria-label={`Reset ${label} to default (${defaultPercent}%)`}
								disabled={saving}
								onClick={() => {
									onChange(defaultPercent);
									thumbRef.current?.focus({ preventScroll: true });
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
					aria-label={`${label}, percent`}
					aria-invalid={invalid || undefined}
					aria-describedby={invalid ? errorID : captionID}
					inputMode="numeric"
					autoComplete="off"
					readOnly={saving}
					className="h-full min-w-0 pl-2 text-xs tabular-nums text-content-primary"
					value={input ?? dragValue ?? threshold}
					onChange={(event) => {
						const raw = event.target.value;
						const percent = /^\d+$/.test(raw)
							? parseThresholdInteger(raw)
							: null;
						setInput(percent === null ? raw : undefined);
						// Hold the preview while another digit could still change the percentage.
						if (/^([1-9]|10)$/.test(raw)) {
							setHeldValue(value);
							releaseValue();
						} else {
							cancelDebounce();
							setHeldValue(undefined);
						}
						onChange(percent ?? undefined);
					}}
					onKeyDown={(event) => {
						if (event.key === "Enter") {
							finishInput();
						}
					}}
					onBlur={finishInput}
				/>
				<InputGroupAddon align="inline-end" className="text-xs">
					<Spinner loading={saving} size="sm" label={`Saving ${label}`}>
						<span aria-hidden>%</span>
					</Spinner>
				</InputGroupAddon>
			</InputGroup>
		</li>
	);
};
