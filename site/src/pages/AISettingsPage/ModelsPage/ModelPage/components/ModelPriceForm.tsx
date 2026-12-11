import { cn } from "cn";
import { useFormik } from "formik";
import { useRef, useState } from "react";
import * as Yup from "yup";
import type { AIModelTokenPrices } from "#/api/typesGenerated";
import { Alert, AlertDescription } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Label } from "#/components/Label/Label";
import { Spinner } from "#/components/Spinner/Spinner";
import { formatMicrosPerMillionTokens } from "#/modules/aiModels/knownModels/catalog";
import { dollarsToMicros, MICROS_PER_DOLLAR } from "#/utils/currency";
import { priceFields } from "../modelPricing";
import { useReportUnsavedChanges } from "./useReportUnsavedChanges";

type PriceFormValues = Record<keyof AIModelTokenPrices, string>;

// Prices are stored in micro-dollars, so six decimals is the finest a price
// can be. Exponents and signs are rejected rather than parsed.
const dollarAmount = /^\d+(\.\d{1,6})?$/;

// Larger prices lose precision as micro-dollars in a JavaScript number.
const maxPriceDollars = Math.floor(Number.MAX_SAFE_INTEGER / MICROS_PER_DOLLAR);

const validationSchema = Yup.object(
	Object.fromEntries(
		priceFields.map(([label, key]) => [
			key,
			Yup.string()
				.matches(dollarAmount, {
					message: `${label} price must be a dollar amount of zero or more, with up to six decimals.`,
					excludeEmptyString: true,
				})
				.test(
					"max",
					`${label} price must be at most $${maxPriceDollars.toLocaleString("en-US")}.`,
					(value) => !value || Number(value) <= maxPriceDollars,
				),
		]),
	),
);

const toDollars = (micros: number | null | undefined): string =>
	micros === null || micros === undefined
		? ""
		: String(micros / MICROS_PER_DOLLAR);

const toFormValues = (price: AIModelTokenPrices | null): PriceFormValues => ({
	input_price: toDollars(price?.input_price),
	output_price: toDollars(price?.output_price),
	cache_read_price: toDollars(price?.cache_read_price),
	cache_write_price: toDollars(price?.cache_write_price),
});

const toMicros = (dollars: string): number | null =>
	dollars.trim() === "" ? null : dollarsToMicros(dollars);

const toPrice = (values: PriceFormValues): AIModelTokenPrices => ({
	input_price: toMicros(values.input_price),
	output_price: toMicros(values.output_price),
	cache_read_price: toMicros(values.cache_read_price),
	cache_write_price: toMicros(values.cache_write_price),
});

const samePrice = (
	a: AIModelTokenPrices | null,
	b: AIModelTokenPrices | null,
): boolean =>
	priceFields.every(([, key]) => (a?.[key] ?? null) === (b?.[key] ?? null));

// Compared as prices, so retyping "3" as "3.00" isn't an edit.
const differsFromPrice = (
	values: PriceFormValues,
	price: AIModelTokenPrices | null,
): boolean =>
	!(
		priceFields.every(
			([, key]) => values[key] === "" || dollarAmount.test(values[key]),
		) && samePrice(toPrice(values), price)
	);

export type ModelPriceFormProps = {
	/** The organization's price, or null when it has none. */
	orgPrice: AIModelTokenPrices | null;
	/**
	 * The site-wide price, shown under each field while there's no organization
	 * price. It's never copied into the form.
	 */
	siteWidePrice: AIModelTokenPrices | null;
	onSave: (price: AIModelTokenPrices) => void;
	/** Removes the organization price, so the site-wide price, if any, applies. */
	onRemove: () => void;
	/**
	 * True while a save runs. Pass the saved price as orgPrice before this turns
	 * false: the form takes its own saved price only while busy, so a price that
	 * arrives later is treated as another admin's and the edits stay.
	 */
	isSaving: boolean;
	isRemoving: boolean;
	error: unknown;
	onUnsavedChangesChange?: (hasUnsavedChanges: boolean) => void;
};

/**
 * Edits the organization price as a whole. A blank field is saved as unset,
 * which the server bills at $0; a price with every field blank is removed
 * with onRemove instead.
 */
export const ModelPriceForm: React.FC<ModelPriceFormProps> = ({
	orgPrice,
	siteWidePrice,
	onSave,
	onRemove,
	isSaving,
	isRemoving,
	error,
	onUnsavedChangesChange,
}) => {
	const firstInputRef = useRef<HTMLInputElement>(null);
	const isBusy = isSaving || isRemoving;
	const { form, hasEdits, requestRemoval } = usePriceDraft(
		orgPrice,
		isBusy,
		onSave,
	);
	const blankCount = priceFields.filter(
		([, key]) => form.values[key].trim() === "",
	).length;
	const allBlank = blankCount === priceFields.length;
	// A successful save reseeds the form with the saved price, so dirty can turn
	// false before isSaving does. Keep the buttons until the save settles.
	const showEditActions = hasEdits || isSaving;
	useReportUnsavedChanges(hasEdits, onUnsavedChangesChange);

	return (
		<form onSubmit={form.handleSubmit} className="flex flex-col gap-4">
			<div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
				{priceFields.map(([label, key], index) => (
					<PriceField
						key={key}
						inputRef={index === 0 ? firstInputRef : undefined}
						label={label}
						name={key}
						value={form.values[key]}
						siteWidePrice={orgPrice ? null : (siteWidePrice?.[key] ?? null)}
						error={form.touched[key] ? form.errors[key] : undefined}
						disabled={isBusy}
						onChange={form.handleChange}
						onBlur={form.handleBlur}
					/>
				))}
			</div>
			{blankCount > 0 && !allBlank && (
				<Alert severity="warning">
					<AlertDescription>
						Blank prices are billed at $0. Enter 0 to make that explicit, or
						fill them in.
					</AlertDescription>
				</Alert>
			)}
			{Boolean(error) && <ErrorAlert error={error} />}
			<PriceFormActions
				showEditActions={showEditActions}
				showRemove={Boolean(orgPrice)}
				canSave={!isBusy && form.isValid && !allBlank}
				isSaving={isSaving}
				isRemoving={isRemoving}
				onCancel={() => {
					form.resetForm();
					// Cancel unmounts itself, so move focus back to the form.
					firstInputRef.current?.focus();
				}}
				onRemove={() => {
					requestRemoval();
					onRemove();
				}}
			/>
		</form>
	);
};

/**
 * The form's values, kept in step with the saved price without dropping a
 * draft: another admin's price replaces the form only when it has no edits,
 * and while busy the form takes only the price it asked to store.
 */
const usePriceDraft = (
	orgPrice: AIModelTokenPrices | null,
	isBusy: boolean,
	onSave: (price: AIModelTokenPrices) => void,
) => {
	// The price the form was last reset to, so a refetch mid-edit keeps the draft.
	const [baselinePrice, setBaselinePrice] = useState(orgPrice);
	// What this form last asked to store: a price, or null for a removal.
	const [requestedPrice, setRequestedPrice] = useState<
		AIModelTokenPrices | null | undefined
	>();
	const form = useFormik<PriceFormValues>({
		initialValues: toFormValues(baselinePrice),
		enableReinitialize: true,
		validationSchema,
		onSubmit: (values) => {
			const price = toPrice(values);
			setRequestedPrice(price);
			onSave(price);
		},
	});

	const hasEdits = form.dirty && differsFromPrice(form.values, baselinePrice);
	const ownChange =
		isBusy &&
		requestedPrice !== undefined &&
		samePrice(orgPrice, requestedPrice);
	if (!samePrice(orgPrice, baselinePrice) && (!hasEdits || ownChange)) {
		setBaselinePrice(orgPrice);
	}

	return {
		form,
		hasEdits,
		requestRemoval: () => setRequestedPrice(null),
	};
};

type PriceFieldProps = {
	inputRef?: React.Ref<HTMLInputElement>;
	label: string;
	name: keyof AIModelTokenPrices;
	value: string;
	/** The site-wide price this field would replace, in micro-dollars. */
	siteWidePrice: number | null;
	error?: string;
	disabled: boolean;
	onChange: React.ChangeEventHandler<HTMLInputElement>;
	onBlur: React.FocusEventHandler<HTMLInputElement>;
};

/** One price, in dollars per million tokens. */
const PriceField: React.FC<PriceFieldProps> = ({
	inputRef,
	label,
	name,
	value,
	siteWidePrice,
	error,
	disabled,
	onChange,
	onBlur,
}) => {
	// Shown as a hint, not a placeholder, so a blank field doesn't look like it
	// uses the site-wide price: it's saved as unset and billed at $0.
	const hint =
		siteWidePrice === null
			? "USD per 1M tokens"
			: `USD per 1M tokens. Site-wide: ${formatMicrosPerMillionTokens(siteWidePrice)}`;
	const fieldId = `org-price-${name}`;
	const hintId = error ? `${fieldId}-error` : `${fieldId}-unit`;
	return (
		<div className="flex min-w-0 flex-col gap-1.5">
			<Label htmlFor={fieldId}>{label}</Label>
			<InputGroup>
				<InputGroupAddon align="inline-start">$</InputGroupAddon>
				<InputGroupInput
					ref={inputRef}
					id={fieldId}
					name={name}
					inputMode="decimal"
					value={value}
					onChange={onChange}
					onBlur={onBlur}
					disabled={disabled}
					aria-invalid={Boolean(error)}
					aria-describedby={hintId}
				/>
			</InputGroup>
			<p
				id={hintId}
				className={cn(
					"m-0 text-xs",
					error ? "text-content-destructive" : "text-content-secondary",
				)}
			>
				{error || hint}
			</p>
		</div>
	);
};

type PriceFormActionsProps = {
	showEditActions: boolean;
	showRemove: boolean;
	canSave: boolean;
	isSaving: boolean;
	isRemoving: boolean;
	onCancel: () => void;
	onRemove: () => void;
};

const PriceFormActions: React.FC<PriceFormActionsProps> = ({
	showEditActions,
	showRemove,
	canSave,
	isSaving,
	isRemoving,
	onCancel,
	onRemove,
}) => {
	const isBusy = isSaving || isRemoving;
	return (
		<div className="flex flex-wrap items-center gap-3">
			{showEditActions && (
				<>
					<Button type="submit" disabled={!canSave}>
						{isSaving && <Spinner loading className="size-4" />}
						Save price
					</Button>
					<Button
						type="button"
						variant="outline"
						disabled={isBusy}
						onClick={onCancel}
					>
						Cancel
					</Button>
				</>
			)}
			{showRemove && (
				<Button
					type="button"
					variant="outline"
					disabled={isBusy}
					onClick={onRemove}
				>
					{isRemoving && <Spinner loading className="size-4" />}
					Remove organization price
				</Button>
			)}
		</div>
	);
};
