import { CheckIcon } from "lucide-react";
import { useId, useState } from "react";
import { keepPreviousData, useQuery } from "react-query";
import { groupsByOrganization } from "#/api/queries/groups";
import { organizationMembers } from "#/api/queries/organizations";
import type {
	Group,
	OrganizationMemberWithUserData,
} from "#/api/typesGenerated";
import { Autocomplete } from "#/components/Autocomplete/Autocomplete";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { getGroupSubtitle, isGroup } from "#/modules/groups";
import { getBuiltinImageDescription } from "#/theme/builtinImages";

type OrganizationMember = OrganizationMemberWithUserData & { id: string };
type AutocompleteOption = OrganizationMember | Group;
export type UserOrGroupAutocompleteValue = AutocompleteOption | null;

type ExcludableOption = { id?: string | null } | null;

type UserOrGroupAutocompleteProps = {
	value: UserOrGroupAutocompleteValue;
	onChange: (value: UserOrGroupAutocompleteValue) => void;
	organizationId: string;
	groupQueryOptions?: ReturnType<typeof groupsByOrganization>;
	exclude: ExcludableOption[];
	label?: string;
	className?: string;
	id?: string;
	triggerAriaLabelledBy?: string;
	triggerRef?: React.Ref<HTMLButtonElement>;
};

const normalizeMember = (
	member: OrganizationMemberWithUserData,
): OrganizationMember => ({
	...member,
	id: member.user_id,
});

export const UserOrGroupAutocomplete: React.FC<
	UserOrGroupAutocompleteProps
> = ({
	value,
	onChange,
	organizationId,
	groupQueryOptions = groupsByOrganization(organizationId),
	exclude,
	label = "Search for user or group",
	className = "w-full sm:w-80",
	id,
	triggerAriaLabelledBy,
	triggerRef,
}) => {
	const labelId = useId();
	const generatedTriggerId = useId();
	const triggerId = id ?? generatedTriggerId;
	const [inputValue, setInputValue] = useState("");
	const [open, setOpen] = useState(false);

	const handleOpenChange = (newOpen: boolean) => {
		setOpen(newOpen);
		if (!newOpen) {
			setInputValue("");
		}
	};

	// Use org members endpoint instead of site-wide /users endpoint.
	// This allows regular org members to see other members in their org
	// for workspace sharing, without needing site-wide user:read permission.
	const membersQuery = useQuery({
		...organizationMembers(organizationId, { limit: 0 }),
		enabled: open,
		placeholderData: keepPreviousData,
	});

	const groupsQuery = useQuery({
		...groupQueryOptions,
		enabled: open,
		placeholderData: keepPreviousData,
	});

	const filterValue = inputValue.trim().toLowerCase();

	// Filter groups by search input (client-side filtering).
	const groupOptions = groupsQuery.data
		? groupsQuery.data.filter((group) => {
				if (!filterValue) {
					return true;
				}
				const haystack = `${group.display_name ?? ""} ${group.name}`.trim();
				return haystack.toLowerCase().includes(filterValue);
			})
		: [];

	// Filter members by search input (client-side filtering since org members
	// endpoint doesn't support search params).
	const userOptions = membersQuery.data?.members
		? membersQuery.data.members
				.filter((member) => {
					if (!filterValue) {
						return true;
					}
					const haystack =
						`${member.name ?? ""} ${member.username} ${member.email}`.toLowerCase();
					return haystack.includes(filterValue);
				})
				.map(normalizeMember)
		: [];

	const excludeIds = exclude
		.map((optionToExclude) => optionToExclude?.id)
		.filter((id): id is string => Boolean(id));

	const options: AutocompleteOption[] = [
		...groupOptions,
		...userOptions,
	].filter((result) => !excludeIds.includes(result.id));

	return (
		<>
			<span id={labelId} hidden>
				{label}
			</span>
			<Autocomplete
				value={value}
				onChange={onChange}
				options={options}
				getOptionValue={(option) => option.id}
				getOptionLabel={(option) =>
					isGroup(option) ? option.display_name || option.name : option.email
				}
				isOptionEqualToValue={(option, optionValue) =>
					option.id === optionValue.id
				}
				renderOption={(option, isSelected) => (
					<div className="flex items-center justify-between w-full">
						<AvatarData
							title={
								isGroup(option)
									? option.display_name || option.name
									: option.username
							}
							subtitle={
								isGroup(option) ? getGroupSubtitle(option) : option.email
							}
							src={option.avatar_url}
							alt={
								isGroup(option)
									? (getBuiltinImageDescription(option.avatar_url) ?? "")
									: ""
							}
						/>
						{isSelected && <CheckIcon className="size-4 shrink-0" />}
					</div>
				)}
				open={open}
				onOpenChange={handleOpenChange}
				inputValue={inputValue}
				onInputChange={setInputValue}
				loading={membersQuery.isFetching || groupsQuery.isFetching}
				placeholder={label}
				noOptionsText="No users or groups found"
				className={className}
				id={triggerId}
				// Once a selection replaces the placeholder, the name is the
				// label followed by the selection the trigger shows.
				triggerAriaLabelledBy={
					triggerAriaLabelledBy ??
					(value ? `${labelId} ${triggerId}` : undefined)
				}
				triggerRef={triggerRef}
			/>
		</>
	);
};
