import { cn } from "cn";
import { useState } from "react";
import { keepPreviousData, useQuery } from "react-query";
import { organizationMembers } from "#/api/queries/organizations";
import { users } from "#/api/queries/users";
import type {
	OrganizationMemberWithUserData,
	ReducedUser,
	User,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { SearchField } from "#/components/SearchField/SearchField";
import { useDebouncedFunction } from "#/hooks/debounce";
import { prepareQuery } from "#/utils/filters";

const DEBOUNCE_MS = 750;

type SelectedUser = ReducedUser | OrganizationMemberWithUserData;

type CommonMultiSelectProps<T extends SelectedUser> = {
	className?: string;
	onChange: (user: T, checked: boolean) => void;
	selected: T[];
	setFilter: (filter: string) => void;
};

type UserAutocompleteProps = CommonMultiSelectProps<User> & {
	filter: string;
};

export const MultiUserSelect: React.FC<UserAutocompleteProps> = ({
	filter,
	setFilter,
	...props
}) => {
	const usersQuery = useQuery({
		...users({
			q: prepareQuery(filter ?? ""),
			limit: 25,
		}),
		placeholderData: keepPreviousData,
	});
	return (
		<InnerMultiSelect<User>
			error={usersQuery.error}
			setFilter={setFilter}
			users={usersQuery.data?.users}
			{...props}
		/>
	);
};

type MemberAutocompleteProps =
	CommonMultiSelectProps<OrganizationMemberWithUserData> & {
		filter: string;
		organizationId: string;
		excludeGroupId?: string;
	};

export const MultiMemberSelect: React.FC<MemberAutocompleteProps> = ({
	filter,
	organizationId,
	excludeGroupId,
	setFilter,
	...props
}) => {
	const membersQuery = useQuery({
		...organizationMembers(organizationId, {
			q: prepareQuery(filter ?? ""),
			limit: 25,
			exclude_group: excludeGroupId,
		}),
		placeholderData: keepPreviousData,
	});
	return (
		<InnerMultiSelect<OrganizationMemberWithUserData>
			error={membersQuery.error}
			setFilter={setFilter}
			users={membersQuery.data?.members}
			{...props}
		/>
	);
};

type UsersTableProps<T extends SelectedUser> = {
	error: unknown;
	onChange: (user: T, checked: boolean) => void;
	selected: readonly T[];
	users: readonly T[] | undefined;
};

const UsersTable = <T extends SelectedUser>({
	error,
	onChange,
	selected,
	users,
}: UsersTableProps<T>) => {
	if (error) {
		return (
			<div className="p-3">
				<ErrorAlert error={error} />
			</div>
		);
	}

	if (!users) {
		return <TableLoader />;
	}

	if (users.length === 0) {
		return (
			<div className="p-3">
				<EmptyState message="No users found" isCompact />
			</div>
		);
	}

	return (
		<div className="flex flex-col">
			{users.map((user, index) => {
				const checked = selected.some((u) => userMatches(u, user));
				return (
					<UserRow
						key={user.username}
						user={user}
						checked={checked}
						isFirst={index === 0}
						isLast={index === users.length - 1}
						onChange={onChange}
					>
						<div className="flex items-center gap-3">
							<Checkbox
								data-testid={`checkbox-${user.username}`}
								checked={checked}
								onClick={(e) => {
									e.stopPropagation();
								}}
								onCheckedChange={(checked) => {
									onChange(user, Boolean(checked));
								}}
								aria-label={`Select user ${user.username}`}
							/>
							<AvatarData
								title={user.username}
								subtitle={user.email}
								src={user.avatar_url}
							/>
						</div>
					</UserRow>
				);
			})}
		</div>
	);
};

type InnerAutocompleteProps<T extends SelectedUser> =
	CommonMultiSelectProps<T> & {
		/** The error is null if not loaded or no error. */
		error: unknown;
		setFilter: (filter: string) => void;
		/** Users are undefined if not loaded or errored. */
		users: readonly T[] | undefined;
	};

const InnerMultiSelect = <T extends SelectedUser>({
	className,
	error,
	onChange,
	selected,
	setFilter,
	users,
}: InnerAutocompleteProps<T>) => {
	const [inputValue, setInputValue] = useState("");
	const { debounced, cancelDebounce } = useDebouncedFunction(
		(nextFilter: string) => {
			setFilter(nextFilter);
		},
		DEBOUNCE_MS,
	);

	return (
		<div className={cn("flex flex-col gap-4", className)}>
			<SearchField
				className="h-12 w-full rounded-lg"
				value={inputValue}
				aria-label="Search users"
				onChange={(query) => {
					setInputValue(query);
					debounced(query);
				}}
				onClear={() => {
					cancelDebounce();
					setInputValue("");
					setFilter("");
				}}
				placeholder="Search users..."
			/>
			<div className="h-96 w-full rounded-lg border">
				<div className="h-full overflow-hidden p-px">
					<div
						className="h-full overflow-y-auto overflow-x-hidden overscroll-contain"
						onWheel={(event) => {
							event.stopPropagation();
						}}
					>
						<UsersTable
							error={error}
							onChange={onChange}
							selected={selected}
							users={users}
						/>
					</div>
				</div>
			</div>
		</div>
	);
};

const TableLoader: React.FC = () => {
	const skeletonRows = Array.from({ length: 6 }, (_, index) => index);

	return (
		<div>
			{skeletonRows.map((row) => (
				<div className="flex min-h-16 items-center px-4 py-3" key={row}>
					<div className="flex items-center gap-3">
						<Checkbox disabled />
						<AvatarDataSkeleton />
					</div>
				</div>
			))}
		</div>
	);
};

type UserRowProps<T extends SelectedUser> = {
	checked: boolean;
	children?: React.ReactNode;
	isFirst: boolean;
	isLast: boolean;
	onChange: (user: T, checked: boolean) => void;
	user: T;
};

const UserRow = <T extends SelectedUser>({
	checked,
	children,
	isFirst,
	isLast,
	onChange,
	user,
}: UserRowProps<T>) => {
	return (
		<div
			data-testid={`user-${user.username}`}
			tabIndex={-1}
			className={cn(
				"cursor-pointer",
				"[&>div]:hover:ring-1 [&>div]:hover:ring-inset [&>div]:hover:ring-border-secondary",
				checked
					? "[&>div]:bg-surface-secondary [&>div]:hover:bg-surface-secondary"
					: undefined,
			)}
			onClick={() => onChange(user, !checked)}
			onKeyDown={(event) => {
				if (event.key === "Enter" || event.key === " ") {
					event.preventDefault();
					onChange(user, !checked);
				}
			}}
		>
			<div
				className={cn(
					"flex min-h-16 items-center px-4 py-3",
					isFirst && "rounded-tl-md rounded-tr-md",
					isLast && "rounded-bl-md rounded-br-md",
				)}
			>
				{children}
			</div>
		</div>
	);
};

function userMatches(a: SelectedUser, b: SelectedUser) {
	const aID = "user_id" in a ? a.user_id : a.id;
	const bID = "user_id" in b ? b.user_id : b.id;
	return aID && bID && aID === bID;
}
