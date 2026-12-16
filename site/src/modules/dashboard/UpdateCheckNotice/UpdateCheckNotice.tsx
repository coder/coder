import { cn } from "cn";
import { SparkleIcon, XIcon } from "lucide-react";
import { Button } from "#/components/Button/Button";
import { docs } from "#/utils/docs";

type UpdateCheckNoticeProps = {
	version: string;
	releaseNotesUrl: string;
	onDismiss: () => void;
	aboveDeploymentBanner?: boolean;
};

/**
 * Fixed-position notice announcing an available Coder release, with links to
 * the release notes and upgrade instructions.
 */
export const UpdateCheckNotice: React.FC<UpdateCheckNoticeProps> = ({
	version,
	releaseNotesUrl,
	onDismiss,
	aboveDeploymentBanner = false,
}) => {
	return (
		<div
			data-testid="update-check-notice"
			role="status"
			className={cn(
				"fixed right-6 z-50 grid w-96 max-w-[calc(100vw-3rem)] grid-cols-[auto_1fr] gap-2",
				"rounded-md border bg-surface-secondary p-3 pr-12 text-sm text-content-secondary shadow-sm",
				// 60px keeps a 24px gap above the 36px deployment banner.
				aboveDeploymentBanner ? "bottom-15" : "bottom-6",
			)}
		>
			<SparkleIcon className="mt-px size-icon-sm text-content-primary" />
			<div className="flex flex-col gap-1">
				<p className="m-0 leading-5 text-content-primary">
					Coder {version} is now available.
				</p>
				<p className="m-0 leading-5">
					View the{" "}
					<a
						href={releaseNotesUrl}
						target="_blank"
						rel="noreferrer"
						className="text-content-link underline hover:no-underline"
					>
						release notes
					</a>{" "}
					and{" "}
					<a
						href={docs("/install/upgrade")}
						target="_blank"
						rel="noreferrer"
						className="text-content-link underline hover:no-underline"
					>
						upgrade instructions
					</a>{" "}
					for more information.
				</p>
			</div>
			<Button
				aria-label="Dismiss"
				size="icon"
				variant="subtle"
				onClick={onDismiss}
				className="absolute top-1.5 right-1.5"
			>
				<XIcon />
			</Button>
		</div>
	);
};
