import { CopyIcon, ExternalLinkIcon } from "lucide-react";
import {
	ContextMenu,
	ContextMenuContent,
	ContextMenuItem,
	ContextMenuTrigger,
} from "#/components/ContextMenu/ContextMenu";
import { toast } from "#/components/Toaster/toast";
import { useClipboard } from "#/hooks/useClipboard";
import { parsePullRequestUrl } from "../utils/pullRequest";

type OverviewPullRequestMenuProps = {
	url: string | undefined;
	children: React.ReactNode;
};

const isModifiedPrimaryClick = (event: React.MouseEvent) =>
	event.button === 0 && (event.metaKey || event.ctrlKey);

export const OverviewPullRequestMenu: React.FC<
	OverviewPullRequestMenuProps
> = ({ url, children }) => {
	const { copyToClipboard } = useClipboard();
	if (!url || !/^https?:\/\//i.test(url)) {
		return children;
	}
	const openPullRequest = () => {
		window.open(url, "_blank", "noopener,noreferrer");
	};
	return (
		<ContextMenu modal={false}>
			<ContextMenuTrigger
				className="contents"
				onMouseDownCapture={(event) => {
					if (!isModifiedPrimaryClick(event)) {
						return;
					}
					event.preventDefault();
					event.stopPropagation();
					openPullRequest();
				}}
				onClickCapture={(event) => {
					if (!isModifiedPrimaryClick(event)) {
						return;
					}
					// The row opens its diff on click, which would take focus back.
					event.preventDefault();
					event.stopPropagation();
				}}
			>
				{children}
			</ContextMenuTrigger>
			<ContextMenuContent
				// Otherwise the overlay treats the portaled menu as an outside
				// press and unmounts it before the item can be selected.
				onPointerDown={(event) => event.stopPropagation()}
			>
				<ContextMenuItem onSelect={openPullRequest}>
					<ExternalLinkIcon aria-hidden />
					{parsePullRequestUrl(url) ? "Open on GitHub" : "Open pull request"}
				</ContextMenuItem>
				<ContextMenuItem
					onSelect={async () => {
						if (await copyToClipboard(url)) {
							toast.success("Link copied to clipboard.");
						}
					}}
				>
					<CopyIcon aria-hidden />
					Copy link
				</ContextMenuItem>
			</ContextMenuContent>
		</ContextMenu>
	);
};
