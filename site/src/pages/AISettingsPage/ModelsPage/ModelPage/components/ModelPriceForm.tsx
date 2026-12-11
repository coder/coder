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
import { MICROS_PER_DOLLAR } from "#/utils/currency";
import { priceFields } from "../modelPricing";
import { useReportUnsavedChanges } from "./useReportUnsavedChanges";

type PriceFormValues = Record<keyof AIModelTokenPrices, string>;

// Prices are stored in micro-dollars, so six decimals is the finest a price
// can be. Exponents and signs are rejected rather than parsed.
const dollarAmount = /^\d+(\.\d{1,6})?$/;

const validationSchema = Yup.object(
	Object.fromEntries(
		priceFields.map(([label, key]) => [
			key,
			Yup.string().matches(
				dollarAmount,
				`${label} price must be a dollar amount of zero or more, with up to six decimals.`,
			),
		]),
	),
);

const toFormValues = (price: AIModelTokenPrices | null): PriceFormValues => {
	const value = (micros: number | null | undefined) =>
		micros === null || micros === undefined
			? ""
			: String(micros / MICROS_PER_DOLLAR);
	return {
		input_price: value(price?.input_price),
		output_price: value(price?.output_price),
		cache_read_price: value(price?.cache_read_price),
		cache_write_price: value(price?.cache_write_price),
	};
};

const toMicros = (dollars: string): number | null =>
	dollars.trim() === ""
		? null
		: Math.round(Number(dollars) * MICROS_PER_DOLLAR);

const samePrice = (
	a: AIModelTokenPrices | null,
	b: AIModelTokenPrices | null,
): boolean =>
	priceFields.every(([, key]) => (a?.[key] ?? null) === (b?.[key] ?? null));

export type ModelPriceFormProps = {
	/** The organization's price, or null when it has none. */
	orgPrice: AIModelTokenPrices | null;
	onSave: (price: AIModelTokenPrices) => void;
	/** Removes the organization price, so the site-wide price, if any, applies. */
	onRemove: () => void;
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
	onSave,
	onRemove,
	isSaving,
	isRemoving,
	error,
	onUnsavedChangesChange,
}) => {
	const firstInputRef = useRef<HTMLInputElement>(null);
	// The price the form was last reset to, so a refetch mid-edit keeps the draft.
	const [baselinePrice, setBaselinePrice] = useState(orgPrice);
	const form = useFormik<PriceFormValues>({
		initialValues: toFormValues(baselinePrice),
		enableReinitialize: true,
		validationSchema,
		onSubmit: (values) => {
			onSave({
				input_price: toMicros(values.input_price),
				output_price: toMicros(values.output_price),
				cache_read_price: toMicros(values.cache_read_price),
				cache_write_price: toMicros(values.cache_write_price),
			});
		},
	});

	const blankCount = priceFields.filter(
		([, key]) => form.values[key].trim() === "",
	).length;
	const allBlank = blankCount === priceFields.length;
	const isBusy = isSaving || isRemoving;
	// While busy, the new price is this form's own save or removal.
	if (!samePrice(orgPrice, baselinePrice) && (!form.dirty || isBusy)) {
		setBaselinePrice(orgPrice);
	}
	// A successful save reseeds the form with the saved price, so dirty can turn
	// false before isSaving does. Keep the buttons until the save settles.
	const showEditActions = form.dirty || isSaving;
	useReportUnsavedChanges(form.dirty, onUnsavedChangesChange);

	return (
		<form onSubmit={form.handleSubmit} className="flex flex-col gap-4">
			<div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
				{priceFields.map(([label, key], index) => {
					const fieldId = `org-price-${key}`;
					const fieldError = form.touched[key] ? form.errors[key] : undefined;
					return (
						<div key={key} className="flex min-w-0 flex-col gap-1.5">
							<Label htmlFor={fieldId}>{label}</Label>
							<InputGroup>
								<InputGroupAddon align="inline-start">$</InputGroupAddon>
								<InputGroupInput
									ref={index === 0 ? firstInputRef : undefined}
									id={fieldId}
									name={key}
									inputMode="decimal"
									value={form.values[key]}
									onChange={form.handleChange}
									onBlur={form.handleBlur}
									disabled={isBusy}
									aria-invalid={Boolean(fieldError)}
									aria-describedby={
										fieldError ? `${fieldId}-error` : `${fieldId}-unit`
									}
								/>
							</InputGroup>
							{fieldError ? (
								<p
									id={`${fieldId}-error`}
									className="m-0 text-xs text-content-destructive"
								>
									{fieldError}
								</p>
							) : (
								<p
									id={`${fieldId}-unit`}
									className="m-0 text-xs text-content-secondary"
								>
									USD per 1M tokens
								</p>
							)}
						</div>
					);
				})}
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
			<div className="flex flex-wrap items-center gap-3">
				{showEditActions && (
					<>
						<Button
							type="submit"
							disabled={isBusy || !form.isValid || allBlank}
						>
							{isSaving && <Spinner loading className="size-4" />}
							Save price
						</Button>
						<Button
							type="button"
							variant="outline"
							disabled={isBusy}
							onClick={() => {
								form.resetForm();
								// Cancel unmounts itself, so move focus back to the form.
								firstInputRef.current?.focus();
							}}
						>
							Cancel
						</Button>
					</>
				)}
				{orgPrice && (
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
		</form>
	);
};
