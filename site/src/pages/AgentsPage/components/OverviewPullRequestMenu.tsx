import { CopyIcon, ExternalLinkIcon } from "lucide-react";
import {
	ContextMenu,
	ContextMenuContent,
	ContextMenuItem,
	ContextMenuTrigger,
} from "#/components/ContextMenu/ContextMenu";
import { toast } from "#/components/Toaster/toast";
import { useClipboard } from "#/hooks/useClipboard";
import { isPrimaryModifierPressed } from "#/utils/platform";

type OverviewPullRequestMenuProps = {
	url: string | undefined;
	children: React.ReactNode;
};

// macOS sends Ctrl-click as a primary click that opens the context menu, so
// only Cmd opens the pull request there.
const isModifiedPrimaryClick = (event: React.MouseEvent) =>
	event.button === 0 && isPrimaryModifierPressed(event);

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
					// A key press clicks the row without a mousedown.
					if (event.detail === 0) {
						openPullRequest();
					}
				}}
			>
				{children}
			</ContextMenuTrigger>
			<ContextMenuContent>
				<ContextMenuItem onSelect={openPullRequest}>
					<ExternalLinkIcon aria-hidden />
					Open pull request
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
