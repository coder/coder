import { ChevronDownIcon, PlusIcon } from "lucide-react";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";

type SelectProviderDropdownProps = {
	/** Text on the trigger button, such as "Add model". */
	label: string;
	align?: "start" | "end";
	/** The menu's items, one per provider. */
	children: React.ReactNode;
};

/** An "Add" button whose menu asks the user to select a provider. */
export const SelectProviderDropdown: React.FC<SelectProviderDropdownProps> = ({
	label,
	align = "end",
	children,
}) => (
	<DropdownMenu>
		<DropdownMenuTrigger asChild>
			<Button variant="outline">
				<PlusIcon />
				<span>{label}</span>
				<ChevronDownIcon className="ml-1 size-icon-xs" />
			</Button>
		</DropdownMenuTrigger>
		<DropdownMenuContent align={align} className="min-w-56">
			<div className="px-2 py-1.5 text-xs text-content-secondary">
				Select a provider
			</div>
			{children}
		</DropdownMenuContent>
	</DropdownMenu>
);
