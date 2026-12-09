import { EllipsisVerticalIcon, LinkIcon, UserPlusIcon } from "lucide-react";
import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	chatACL,
	setChatGroupRole,
	setChatUserRole,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { CheckIcon } from "#/components/AnimatedIcons/Check";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Button } from "#/components/Button/Button";
import { CopiedStatus } from "#/components/CopyButton/CopyButton";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { Label } from "#/components/Label/Label";
import { PopoverContent } from "#/components/Popover/Popover";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useClipboard } from "#/hooks/useClipboard";
import { getGroupSubtitle, isGroup } from "#/modules/groups";
import {
	UserOrGroupAutocomplete,
	type UserOrGroupAutocompleteValue,
} from "#/modules/workspaces/WorkspaceSharingForm/UserOrGroupAutocomplete";
import { getBuiltinImageDescription } from "#/theme/builtinImages";

type ChatSharingPopoverContentProps = {
	chatId: string;
	organizationId: string;
	open: boolean;
};

type MemberRowMenuProps = {
	disabled: boolean;
	onRemove: () => void;
};

const ReadRoleBadge: React.FC = () => (
	<span className="inline-block shrink-0 rounded-md bg-surface-secondary px-2 py-0.5 text-xs leading-5">
		Read
	</span>
);

const MemberRowMenu: React.FC<MemberRowMenuProps> = ({
	disabled,
	onRemove,
}) => (
	<DropdownMenu>
		<DropdownMenuTrigger asChild>
			<Button
				size="icon-lg"
				variant="subtle"
				aria-label="Open menu"
				disabled={disabled}
			>
				<EllipsisVerticalIcon aria-hidden="true" />
			</Button>
		</DropdownMenuTrigger>
		<DropdownMenuContent align="end">
			<DropdownMenuItem
				className="text-content-destructive focus:text-content-destructive"
				onClick={onRemove}
			>
				Remove
			</DropdownMenuItem>
		</DropdownMenuContent>
	</DropdownMenu>
);

type AddChatMemberFormProps = {
	isLoading: boolean;
	onSubmit: () => void;
	disabled: boolean;
	children: React.ReactNode;
};

const AddChatMemberForm: React.FC<AddChatMemberFormProps> = ({
	isLoading,
	onSubmit,
	disabled,
	children,
}) => (
	<form action={onSubmit}>
		<div className="flex flex-col gap-2 sm:flex-row sm:items-end">
			<div className="min-w-0 flex-1">{children}</div>
			<Button
				disabled={disabled || isLoading}
				type="submit"
				className="w-full sm:w-auto"
			>
				<Spinner loading={isLoading}>
					<UserPlusIcon className="size-icon-sm" />
				</Spinner>
				Add member
			</Button>
		</div>
	</form>
);

type SharedMemberEntry =
	| { kind: "group"; group: TypesGen.ChatGroup }
	| { kind: "user"; user: TypesGen.ChatUser };

const MemberIdentity: React.FC<{ member: SharedMemberEntry }> = ({
	member,
}) => {
	if (member.kind === "group") {
		const { group } = member;
		return (
			<AvatarData
				title={group.display_name || group.name}
				subtitle={getGroupSubtitle(group)}
				src={group.avatar_url}
				avatar={
					<Avatar
						src={group.avatar_url}
						alt={getBuiltinImageDescription(group.avatar_url) ?? ""}
						fallback={group.display_name || group.name}
						variant="icon"
					/>
				}
			/>
		);
	}

	const { user } = member;
	return (
		<AvatarData
			title={user.username}
			subtitle={user.name}
			src={user.avatar_url}
		/>
	);
};

type CopyChatLinkButtonProps = {
	chatId: string;
};

/**
 * Copies the absolute chat URL so it can be shared from contexts without an
 * address bar, such as an installed PWA.
 */
const CopyChatLinkButton: React.FC<CopyChatLinkButtonProps> = ({ chatId }) => {
	const { copyToClipboard, showCopiedSuccess } = useClipboard();
	const chatLink = new URL(`/agents/${chatId}`, window.location.origin).href;

	return (
		<>
			<Button
				size="sm"
				variant="outline"
				onClick={() => {
					void copyToClipboard(chatLink);
				}}
			>
				{showCopiedSuccess ? <CheckIcon /> : <LinkIcon />}
				{showCopiedSuccess ? "Copied" : "Copy link"}
			</Button>
			<CopiedStatus show={showCopiedSuccess} />
		</>
	);
};

export const ChatSharingPopoverContent: React.FC<
	ChatSharingPopoverContentProps
> = ({ chatId, organizationId, open }) => {
	const { user: currentUser } = useAuthenticated();
	const queryClient = useQueryClient();
	const [selectedOption, setSelectedOption] =
		useState<UserOrGroupAutocompleteValue>(null);
	const autocompleteId = useId();
	const autocompleteLabelId = `${autocompleteId}-label`;

	const aclQuery = useQuery({
		...chatACL(chatId),
		enabled: open,
	});

	const {
		error: userRoleError,
		isPending: isUserRolePending,
		mutate: mutateUserRole,
		reset: resetUserRole,
	} = useMutation(setChatUserRole(queryClient));
	const {
		error: groupRoleError,
		isPending: isGroupRolePending,
		mutate: mutateGroupRole,
		reset: resetGroupRole,
	} = useMutation(setChatGroupRole(queryClient));

	const mutationError = userRoleError ?? groupRoleError;
	const isMutating = isUserRolePending || isGroupRolePending;

	const acl = aclQuery.data;
	const users = (acl?.users ?? []).filter((user) => user.id !== currentUser.id);
	const groups = acl?.groups ?? [];
	const excludeFromAutocomplete = [...users, ...groups, currentUser];
	const sharedMembers: readonly SharedMemberEntry[] = [
		...groups.map((group) => ({ kind: "group" as const, group })),
		...users.map((user) => ({ kind: "user" as const, user })),
	];

	const updateRole = (
		kind: "group" | "user",
		id: string,
		role: TypesGen.ChatRole | "",
		onSuccess: () => void,
	) => {
		if (isMutating) {
			return;
		}
		resetUserRole();
		resetGroupRole();
		if (kind === "group") {
			mutateGroupRole({ chatId, groupId: id, role }, { onSuccess });
		} else {
			mutateUserRole({ chatId, userId: id, role }, { onSuccess });
		}
	};

	const handleAddMember = () => {
		if (
			!selectedOption ||
			(!isGroup(selectedOption) && selectedOption.id === currentUser.id)
		) {
			return;
		}
		const kind = isGroup(selectedOption) ? "group" : "user";
		updateRole(kind, selectedOption.id, "read", () => {
			setSelectedOption(null);
			toast.success(
				kind === "group" ? "Group added to chat." : "Member added to chat.",
			);
		});
	};

	const handleRemoveMember = (member: SharedMemberEntry) => {
		const id = member.kind === "group" ? member.group.id : member.user.id;
		updateRole(member.kind, id, "", () => {
			toast.success(
				member.kind === "group"
					? "Group removed from chat."
					: "Member removed from chat.",
			);
		});
	};

	return (
		<PopoverContent
			align="end"
			className="w-[calc(100vw-2rem)] p-3 sm:w-145 sm:p-4"
		>
			<div className="flex items-center justify-between gap-2 mb-4">
				<h3 className="text-lg font-semibold m-0">Chat sharing</h3>
				<CopyChatLinkButton chatId={chatId} />
			</div>

			<div className="flex flex-col gap-4">
				{mutationError && <ErrorAlert error={mutationError} />}
				{aclQuery.error && <ErrorAlert error={aclQuery.error} />}

				{aclQuery.isLoading ? (
					<div role="status" className="flex flex-col items-center gap-4 py-8">
						<Spinner loading />
						<span>Loading chat sharing</span>
					</div>
				) : acl ? (
					<>
						<AddChatMemberForm
							isLoading={isMutating}
							disabled={!selectedOption}
							onSubmit={handleAddMember}
						>
							<div className="flex flex-col gap-2">
								<Label id={autocompleteLabelId}>User or group</Label>
								<UserOrGroupAutocomplete
									id={autocompleteId}
									// The name is the label, then the selection the trigger shows.
									triggerAriaLabelledBy={`${autocompleteLabelId} ${autocompleteId}`}
									value={selectedOption}
									onChange={setSelectedOption}
									organizationId={organizationId}
									exclude={excludeFromAutocomplete}
									className="w-full sm:w-80"
								/>
							</div>
						</AddChatMemberForm>

						{sharedMembers.length === 0 ? (
							<div className="flex min-h-44 flex-col items-center justify-center px-6 py-6 text-center">
								<h4 className="m-0 text-sm text-content-secondary">
									No shared members or groups yet
								</h4>
								<p className="m-0 mt-2 text-sm text-content-secondary">
									Add a member or group using the controls above.
								</p>
							</div>
						) : (
							<>
								<div className="max-h-[min(60vh,24rem)] overflow-y-auto rounded-md border sm:hidden">
									{sharedMembers.map((member) => (
										<div
											key={
												member.kind === "group"
													? member.group.id
													: member.user.id
											}
											className="flex items-center justify-between gap-3 border-b last:border-b-0 px-1 py-3"
										>
											<div className="min-w-0 flex-1">
												<MemberIdentity member={member} />
											</div>
											<div className="flex shrink-0 items-center gap-2">
												<ReadRoleBadge />
												<MemberRowMenu
													disabled={isMutating}
													onRemove={() => handleRemoveMember(member)}
												/>
											</div>
										</div>
									))}
								</div>
								<div className="hidden sm:block">
									<Table
										aria-label="Shared chat members and groups"
										wrapperClassName="max-h-60 overflow-y-auto"
									>
										<TableHeader>
											<TableRow>
												<TableHead className="sticky top-0 z-10 w-[50%] bg-surface-primary py-2">
													Member
												</TableHead>
												<TableHead className="sticky top-0 z-10 w-[40%] bg-surface-primary py-2">
													Role
												</TableHead>
												<TableHead className="sticky top-0 z-10 w-[10%] bg-surface-primary py-2">
													<span className="sr-only">Actions</span>
												</TableHead>
											</TableRow>
										</TableHeader>
										<TableBody>
											{sharedMembers.map((member) => (
												<TableRow
													key={
														member.kind === "group"
															? member.group.id
															: member.user.id
													}
												>
													<TableCell className="py-2 w-[50%]">
														<MemberIdentity member={member} />
													</TableCell>
													<TableCell className="py-2 w-[40%]">
														<ReadRoleBadge />
													</TableCell>
													<TableCell className="py-2 w-[10%]">
														<MemberRowMenu
															disabled={isMutating}
															onRemove={() => handleRemoveMember(member)}
														/>
													</TableCell>
												</TableRow>
											))}
										</TableBody>
									</Table>
								</div>
							</>
						)}
					</>
				) : null}
			</div>
		</PopoverContent>
	);
};
