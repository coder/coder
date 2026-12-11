import { Button } from "#/components/Button/Button";
import {
	Combobox,
	ComboboxButton,
	ComboboxContent,
	ComboboxEmpty,
	ComboboxInput,
	ComboboxItem,
	ComboboxList,
	type ComboboxOption,
	ComboboxTrigger,
} from "#/components/Combobox/Combobox";
import { FormField } from "#/components/FormField/FormField";
import { Spinner } from "#/components/Spinner/Spinner";
import type { FormHelpers } from "#/utils/formUtils";

type AutomationSearchFieldProps = {
	field: FormHelpers;
	label: string;
	value: string;
	onChange: (value: string) => void;
	options: readonly ComboboxOption[];
	placeholder: string;
	emptyMessage: string;
	disabled: boolean;
	required?: boolean;
	loading?: boolean;
	noneLabel?: string;
	hasMore?: boolean;
	loadingMore?: boolean;
	onLoadMore?: () => void;
};

/** Required selections remain selected when picked again; None clears optional ones. */
export const AutomationSearchField: React.FC<AutomationSearchFieldProps> = ({
	field,
	label,
	value,
	onChange,
	options,
	placeholder,
	emptyMessage,
	disabled,
	required,
	loading,
	noneLabel,
	hasMore,
	loadingMore,
	onLoadMore,
}: AutomationSearchFieldProps) => {
	let triggerPlaceholder = noneLabel ?? placeholder;
	if (loading && options.length === 0) {
		triggerPlaceholder = `Loading ${label.toLowerCase()}...`;
	} else if (value) {
		triggerPlaceholder = "Selected option unavailable";
	}

	return (
		<FormField
			field={field}
			label={label}
			required={required}
			control={({
				id: controlId,
				"aria-invalid": invalid,
				"aria-describedby": describedBy,
			}) => (
				<Combobox
					value={value}
					onValueChange={(next) => {
						if (next && next !== "__none__") onChange(next);
					}}
				>
					<ComboboxTrigger asChild>
						<ComboboxButton
							id={controlId}
							aria-invalid={invalid}
							aria-describedby={describedBy}
							type="button"
							className="w-full min-w-0"
							disabled={disabled || (loading && options.length === 0)}
							selectedOption={options.find((option) => option.value === value)}
							placeholder={triggerPlaceholder}
						/>
					</ComboboxTrigger>
					<ComboboxContent
						aria-label={`${label} options`}
						label={`Search ${label.toLowerCase()}`}
						className="w-72 max-w-[calc(100vw-2rem)] p-0"
					>
						<ComboboxInput
							placeholder={`Search ${label.toLowerCase()}...`}
							disabled={disabled}
						/>
						<ComboboxList className="max-h-64 overflow-y-auto">
							{noneLabel && (
								<ComboboxItem
									value="__none__"
									onSelect={() => onChange("")}
									disabled={disabled}
								>
									{noneLabel}
								</ComboboxItem>
							)}
							{options.map((option) => (
								<ComboboxItem
									key={option.value}
									value={option.value}
									keywords={[option.label]}
									disabled={disabled}
								>
									<span className="truncate">{option.label}</span>
								</ComboboxItem>
							))}
						</ComboboxList>
						<ComboboxEmpty>{emptyMessage}</ComboboxEmpty>
						{hasMore && onLoadMore && (
							<div className="border-t p-2">
								<Button
									type="button"
									variant="outline"
									className="w-full"
									onClick={onLoadMore}
									onKeyDown={(event) => {
										// cmdk treats Enter as option selection unless propagation stops.
										if (event.key === "Enter") event.stopPropagation();
									}}
									disabled={disabled || loadingMore}
								>
									<Spinner loading={loadingMore} />
									Load more chats
								</Button>
							</div>
						)}
					</ComboboxContent>
				</Combobox>
			)}
		/>
	);
};
