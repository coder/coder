import { CopyIcon, ExternalLinkIcon } from "lucide-react";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { toast } from "#/components/Toaster/toast";
import { TooltipTrigger } from "#/components/Tooltip/Tooltip";
import { useClipboard } from "#/hooks/useClipboard";
import { parsePullRequestUrl } from "../utils/pullRequest";

type OverviewPullRequestMenuProps = {
	url: string;
	className: string;
	children: React.ReactNode;
};

/** The whole overview row triggers the menu, except for direct-open shortcuts. */
export const OverviewPullRequestMenu: React.FC<
	OverviewPullRequestMenuProps
> = ({ url, className, children }) => {
	const { copyToClipboard } = useClipboard();
	const openPullRequest = () => {
		window.open(url, "_blank", "noopener,noreferrer");
	};
	return (
		<DropdownMenu>
			<TooltipTrigger asChild>
				<DropdownMenuTrigger
					className={className}
					onPointerDown={(event) => {
						// Radix opens on pointer down, before the shortcut click fires.
						if (event.metaKey || event.ctrlKey) {
							event.preventDefault();
						}
					}}
					onClick={(event) => {
						if (event.metaKey || event.ctrlKey) {
							openPullRequest();
						}
					}}
				>
					{children}
				</DropdownMenuTrigger>
			</TooltipTrigger>
			<DropdownMenuContent
				align="start"
				// Otherwise the overlay treats the portaled menu as an outside
				// press and unmounts it before the item can be selected.
				onPointerDown={(event) => event.stopPropagation()}
			>
				<DropdownMenuItem onSelect={openPullRequest}>
					<ExternalLinkIcon aria-hidden />
					{parsePullRequestUrl(url) ? "Open on GitHub" : "Open pull request"}
				</DropdownMenuItem>
				<DropdownMenuItem
					onSelect={async () => {
						if (await copyToClipboard(url)) {
							toast.success("Link copied to clipboard.");
						}
					}}
				>
					<CopyIcon aria-hidden />
					Copy link
				</DropdownMenuItem>
			</DropdownMenuContent>
		</DropdownMenu>
	);
};
