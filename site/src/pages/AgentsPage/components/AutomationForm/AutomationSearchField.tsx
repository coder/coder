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
	allowNone?: boolean;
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
	allowNone,
	hasMore,
	loadingMore,
	onLoadMore,
}) => {
	const selectedOption = options.find((option) => option.value === value);
	let triggerPlaceholder = placeholder;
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
			control={(control) => (
				<Combobox
					value={value}
					onValueChange={(next) => {
						if (next) onChange(next === "__none__" ? "" : next);
					}}
				>
					<ComboboxTrigger asChild>
						<ComboboxButton
							{...control}
							type="button"
							className="w-full min-w-0 pr-3 disabled:text-content-secondary [&>svg]:size-icon-sm [&>svg]:p-0"
							disabled={disabled || (loading && options.length === 0)}
							selectedOption={selectedOption}
							aria-label={`${label}, ${selectedOption?.label ?? triggerPlaceholder}`}
							placeholder={triggerPlaceholder}
						/>
					</ComboboxTrigger>
					<ComboboxContent
						aria-label={`${label} options`}
						label={`Search ${label.toLowerCase()}`}
						className="w-72 p-0"
					>
						<ComboboxInput
							placeholder={`Search ${label.toLowerCase()}...`}
							disabled={disabled}
						/>
						<ComboboxList className="max-h-64 overflow-y-auto">
							{allowNone && (
								<ComboboxItem value="__none__" disabled={disabled}>
									{placeholder}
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
