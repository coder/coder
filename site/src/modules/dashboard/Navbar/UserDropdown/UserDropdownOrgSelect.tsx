import { CheckIcon } from "lucide-react";
import { useId, useRef, useState } from "react";
import type {
	MinimalOrganization,
	UserOrganizationAISpend,
} from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	Command,
	CommandItem,
	CommandList,
} from "#/components/Command/Command";
import { DropdownMenuItem } from "#/components/DropdownMenu/DropdownMenu";
import {
	Popover,
	PopoverAnchor,
	PopoverContent,
} from "#/components/Popover/Popover";
import { SeverityBadge, severityIndicators } from "./severityIndicators";
import { getSpendSeverity, toViewedSpend } from "./viewedSpend";

type UserDropdownOrgSelectProps = {
	organizations: readonly MinimalOrganization[];
	selected: MinimalOrganization;
	spendByOrganization?: ReadonlyMap<string, UserOrganizationAISpend>;
	onSelectedOrgIdChange: (orgId: string) => void;
};

const orgName = (org: MinimalOrganization) => org.display_name || org.name;

type OrgAvatarProps = { org: MinimalOrganization };

const OrgAvatar: React.FC<OrgAvatarProps> = ({ org }) => (
	// Decorative: the organization name is rendered next to it.
	<Avatar aria-hidden size="sm" src={org.icon} fallback={orgName(org)} />
);

/**
 * Selects the organization whose usage the user menu shows.
 */
export const UserDropdownOrgSelect: React.FC<UserDropdownOrgSelectProps> = ({
	organizations,
	selected,
	spendByOrganization,
	onSelectedOrgIdChange,
}) => {
	const [open, setOpen] = useState(false);
	const triggerRef = useRef<HTMLDivElement>(null);
	const commandRef = useRef<HTMLDivElement>(null);
	const focusTriggerOnCloseRef = useRef(false);
	const listId = useId();

	return (
		<Popover open={open} onOpenChange={setOpen}>
			<PopoverAnchor asChild>
				<DropdownMenuItem
					ref={triggerRef}
					// The avatar fallback initials would otherwise prefix typeahead.
					textValue={orgName(selected)}
					aria-expanded={open}
					aria-controls={open ? listId : undefined}
					aria-haspopup="listbox"
					aria-label={`Organization: ${orgName(selected)}`}
					onSelect={(event) => {
						event.preventDefault();
						setOpen(!open);
					}}
				>
					<OrgAvatar org={selected} />
					<span className="min-w-0 flex-1 truncate">{orgName(selected)}</span>
					<ChevronDownIcon
						aria-hidden
						open={open}
						className="text-content-secondary"
					/>
				</DropdownMenuItem>
			</PopoverAnchor>
			<PopoverContent
				align="start"
				side="bottom"
				className="w-65 p-1"
				aria-label="Organization"
				onFocusOutside={(event) => {
					// The parent menu briefly takes focus while this popover opens.
					if (event.target === triggerRef.current?.closest('[role="menu"]')) {
						event.preventDefault();
					}
				}}
				onOpenAutoFocus={(event) => {
					event.preventDefault();
					commandRef.current?.focus();
				}}
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					if (focusTriggerOnCloseRef.current) {
						triggerRef.current?.focus();
						focusTriggerOnCloseRef.current = false;
					}
				}}
				onEscapeKeyDown={(event) => {
					event.preventDefault();
					focusTriggerOnCloseRef.current = true;
					setOpen(false);
				}}
			>
				<Command
					ref={commandRef}
					defaultValue={selected.id}
					loop
					label="Organization"
				>
					<CommandList id={listId} role="listbox">
						{organizations.map((organization) => {
							const spend = spendByOrganization?.get(organization.id);
							const indicator = spend
								? severityIndicators[getSpendSeverity(toViewedSpend(spend))]
								: undefined;
							const isSelected = organization.id === selected.id;
							return (
								<CommandItem
									key={organization.id}
									value={organization.id}
									keywords={[orgName(organization)]}
									aria-selected={isSelected}
									aria-current={isSelected ? "true" : undefined}
									className="gap-2 font-normal"
									onSelect={() => {
										onSelectedOrgIdChange(organization.id);
										focusTriggerOnCloseRef.current = true;
										setOpen(false);
									}}
								>
									<OrgAvatar org={organization} />
									<span className="min-w-0 truncate">
										{orgName(organization)}
									</span>
									{indicator && (
										<SeverityBadge indicator={indicator}>
											<span className="sr-only">. {indicator.label}</span>
										</SeverityBadge>
									)}
									{isSelected && (
										<CheckIcon aria-hidden className="ml-auto size-4" />
									)}
								</CommandItem>
							);
						})}
					</CommandList>
				</Command>
			</PopoverContent>
		</Popover>
	);
};
