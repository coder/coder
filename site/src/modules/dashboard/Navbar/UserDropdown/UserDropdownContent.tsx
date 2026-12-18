import {
	CircleUserIcon,
	CopyIcon,
	LogOutIcon,
	MonitorIcon,
	SquareArrowOutUpRightIcon,
	TerminalIcon,
} from "lucide-react";
import { createPortal } from "react-dom";
import { Link } from "react-router";
import type * as TypesGen from "#/api/typesGenerated";
import { CheckIcon } from "#/components/AnimatedIcons/Check";
import { CopiedStatus } from "#/components/CopyButton/CopyButton";
import {
	DropdownMenuItem,
	DropdownMenuSeparator,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useClipboard } from "#/hooks/useClipboard";
import { supportsCoderDesktop } from "#/utils/platform";
import { SupportIcon } from "../SupportIcon";

const CODER_DESKTOP_DOCS_URL = "https://coder.com/docs/user-guides/desktop";

const CodernautsSVG = () => (
	<svg
		viewBox="0 0 24 24"
		fill="none"
		stroke="currentColor"
		strokeWidth="1.5"
		strokeLinecap="round"
		strokeLinejoin="round"
		xmlns="http://www.w3.org/2000/svg"
	>
		<path d="M7,10 L5,15 L19,15 L17,10 Z" />
		<path d="M8,10 L9,7 L11,5 L13,5 L15,7 L16,10" />
		<line x1="6" y1="15" x2="4" y2="19" />
		<line x1="2" y1="19" x2="6" y2="19" />
		<line x1="18" y1="15" x2="20" y2="19" />
		<line x1="18" y1="19" x2="22" y2="19" />
		<path d="M10,15 L10.5,18 L13.5,18 L14,15" />
	</svg>
);

// Radix moves focus from an item to the menu on pointerleave, which blurs the
// item and closes its tooltip before the pointer can reach it (WCAG 1.4.13).
const keepFocusOnPointerLeave = (event: React.PointerEvent) => {
	event.preventDefault();
};

type UserDropdownContentProps = {
	user: TypesGen.User;
	buildInfo?: TypesGen.BuildInfoResponse;
	/** Extra content for the profile area, rendered below the profile link
	 * (e.g. AI spend). The consumer supplies its own separator if needed. */
	profileExtra?: React.ReactNode;
	supportLinks: readonly TypesGen.LinkConfig[];
	codernautsEnabled?: boolean;
	onSignOut: () => void;
	/** Premium trial entry, rendered above the build info. */
	trialCta?: React.ReactNode;
};

export const UserDropdownContent: React.FC<UserDropdownContentProps> = ({
	user,
	buildInfo,
	profileExtra,
	supportLinks,
	codernautsEnabled = true,
	onSignOut,
	trialCta,
}) => {
	const { showCopiedSuccess, copyToClipboard } = useClipboard();

	return (
		<>
			<DropdownMenuItem className="flex items-center gap-3" asChild>
				<Link to="/settings/account">
					<div className="flex flex-col">
						<span className="text-content-primary">{user.username}</span>
						<span className="text-xs font-semibold">{user.email}</span>
					</div>
				</Link>
			</DropdownMenuItem>
			{profileExtra}
			<DropdownMenuSeparator />
			{supportsCoderDesktop() && (
				<DropdownMenuItem asChild>
					<a href={CODER_DESKTOP_DOCS_URL} target="_blank" rel="noreferrer">
						<MonitorIcon />
						<span>Install Coder Desktop</span>
					</a>
				</DropdownMenuItem>
			)}
			<DropdownMenuItem asChild>
				<Link to="/install">
					<TerminalIcon />
					<span>Install CLI</span>
				</Link>
			</DropdownMenuItem>
			<DropdownMenuItem asChild>
				<Link to="/settings/account">
					<CircleUserIcon />
					<span>Account</span>
				</Link>
			</DropdownMenuItem>
			<DropdownMenuItem onClick={onSignOut}>
				<LogOutIcon />
				<span>Sign out</span>
			</DropdownMenuItem>
			{supportLinks && supportLinks.length > 0 && (
				<>
					<DropdownMenuSeparator />
					{supportLinks.map((link) => (
						<DropdownMenuItem key={link.name} asChild>
							<a href={link.target} target="_blank" rel="noreferrer">
								{link.icon && <SupportIcon icon={link.icon} />}
								<span>{link.name}</span>
							</a>
						</DropdownMenuItem>
					))}
				</>
			)}
			{codernautsEnabled && (
				<DropdownMenuItem asChild>
					<Link to="/coder-cup">
						<CodernautsSVG />
						<span>Codernauts</span>
					</Link>
				</DropdownMenuItem>
			)}
			{trialCta}
			<DropdownMenuSeparator />
			<Tooltip>
				<TooltipTrigger asChild>
					<DropdownMenuItem
						className="text-xs"
						onPointerLeave={keepFocusOnPointerLeave}
						asChild
					>
						<a
							href={buildInfo?.external_url}
							className="flex items-center gap-2"
							target="_blank"
							rel="noreferrer"
						>
							<span className="flex-1">
								{buildInfo?.version}
								<span className="sr-only"> (opens in new tab)</span>
							</span>
							<SquareArrowOutUpRightIcon className="size-icon-xs!" />
						</a>
					</DropdownMenuItem>
				</TooltipTrigger>
				<TooltipContent side="left">Browse the source code</TooltipContent>
			</Tooltip>
			{buildInfo?.deployment_id &&
				// Screen readers miss a live region inside a menuitem, and a menu
				// may only contain items, so announce outside the menu.
				createPortal(<CopiedStatus show={showCopiedSuccess} />, document.body)}
			{buildInfo?.deployment_id && (
				<Tooltip>
					<TooltipTrigger asChild>
						<DropdownMenuItem
							className="text-xs"
							onPointerLeave={keepFocusOnPointerLeave}
							onSelect={(e) => {
								e.preventDefault();
								copyToClipboard(buildInfo.deployment_id);
							}}
						>
							<span className="truncate flex-1">{buildInfo.deployment_id}</span>
							{showCopiedSuccess ? (
								<CheckIcon className="size-icon-xs! ml-auto" />
							) : (
								<CopyIcon className="size-icon-xs! ml-auto" />
							)}
						</DropdownMenuItem>
					</TooltipTrigger>
					<TooltipContent side="left">
						{showCopiedSuccess ? "Copied!" : "Copy deployment ID"}
					</TooltipContent>
				</Tooltip>
			)}
			<DropdownMenuItem className="text-xs" disabled>
				<span>&copy; {new Date().getFullYear()} Coder Technologies, Inc.</span>
			</DropdownMenuItem>
		</>
	);
};
