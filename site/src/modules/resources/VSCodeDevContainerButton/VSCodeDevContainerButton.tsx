import { useId, useLayoutEffect, useRef, useState } from "react";
import { API } from "#/api/api";
import type { DisplayApp } from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { withNewVSCodeWindow } from "#/modules/apps/apps";
import { AgentButton } from "../AgentButton";
import { DisplayAppNameMap } from "../AppLink/AppLink";

type VSCodeDevContainerButtonProps = {
	userName: string;
	workspaceName: string;
	agentName?: string;
	devContainerName: string;
	devContainerFolder: string;
	localWorkspaceFolder: string;
	localConfigFile: string;
	displayApps: readonly DisplayApp[];
};

type VSCodeVariant = "vscode" | "vscode-insiders";

const VARIANT_KEY = "vscode-variant";

const isVSCodeVariant = (value: string | null): value is VSCodeVariant => {
	return value === "vscode" || value === "vscode-insiders";
};

export const VSCodeDevContainerButton: React.FC<
	VSCodeDevContainerButtonProps
> = (props) => {
	const [isVariantMenuOpen, setIsVariantMenuOpen] = useState(false);
	const [variant, setVariant] = useState<VSCodeVariant>(() => {
		const previousVariant = localStorage.getItem(VARIANT_KEY);
		return isVSCodeVariant(previousVariant) ? previousVariant : "vscode";
	});
	const menuAnchorRef = useRef<HTMLDivElement>(null);
	const menuContentId = useId();
	const [menuWidth, setMenuWidth] = useState<number | undefined>(undefined);

	useLayoutEffect(() => {
		if (isVariantMenuOpen) {
			setMenuWidth(menuAnchorRef.current?.clientWidth);
		}
	}, [isVariantMenuOpen]);

	const selectVariant = (nextVariant: VSCodeVariant) => {
		localStorage.setItem(VARIANT_KEY, nextVariant);
		setVariant(nextVariant);
	};

	const includesVSCodeDesktop = props.displayApps.includes("vscode");
	const includesVSCodeInsiders = props.displayApps.includes("vscode_insiders");

	return includesVSCodeDesktop && includesVSCodeInsiders ? (
		<div ref={menuAnchorRef} className="inline-flex items-center gap-1">
			{variant === "vscode" ? (
				<VSCodeButton {...props} />
			) : (
				<VSCodeInsidersButton {...props} />
			)}

			<DropdownMenu
				open={isVariantMenuOpen}
				onOpenChange={setIsVariantMenuOpen}
			>
				<DropdownMenuTrigger asChild>
					<AgentButton
						aria-controls={isVariantMenuOpen ? menuContentId : undefined}
						aria-label="select VSCode variant"
						size="icon-lg"
					>
						<ChevronDownIcon open={isVariantMenuOpen} />
					</AgentButton>
				</DropdownMenuTrigger>

				<DropdownMenuContent
					id={menuContentId}
					align="end"
					collisionPadding={16}
					style={{ width: menuWidth }}
				>
					<DropdownMenuItem
						onClick={() => {
							selectVariant("vscode");
						}}
					>
						<ExternalImage src="/icon/code.svg" alt="" className="size-3" />
						{DisplayAppNameMap.vscode}
					</DropdownMenuItem>
					<DropdownMenuItem
						onClick={() => {
							selectVariant("vscode-insiders");
						}}
					>
						<ExternalImage
							src="/icon/code-insiders.svg"
							alt=""
							className="size-3"
						/>
						{DisplayAppNameMap.vscode_insiders}
					</DropdownMenuItem>
				</DropdownMenuContent>
			</DropdownMenu>
		</div>
	) : includesVSCodeDesktop ? (
		<VSCodeButton {...props} />
	) : includesVSCodeInsiders ? (
		<VSCodeInsidersButton {...props} />
	) : null;
};

const VSCodeButton: React.FC<VSCodeDevContainerButtonProps> = ({
	userName,
	workspaceName,
	agentName,
	devContainerName,
	devContainerFolder,
	localWorkspaceFolder,
	localConfigFile,
}) => {
	const [loading, setLoading] = useState(false);

	return (
		<AgentButton
			disabled={loading}
			onClick={() => {
				setLoading(true);
				API.getApiKey()
					.then(({ key }) => {
						const query = new URLSearchParams({
							owner: userName,
							workspace: workspaceName,
							url: location.origin,
							token: key,
							devContainerName,
							devContainerFolder,
							localWorkspaceFolder,
							localConfigFile,
						});
						if (agentName) {
							query.set("agent", agentName);
						}

						location.href = withNewVSCodeWindow(
							`vscode://coder.coder-remote/openDevContainer?${query.toString()}`,
						);
					})
					.catch((ex) => {
						console.error(ex);
					})
					.finally(() => {
						setLoading(false);
					});
			}}
		>
			<ExternalImage src="/icon/code.svg" alt="" />
			{DisplayAppNameMap.vscode}
		</AgentButton>
	);
};

const VSCodeInsidersButton: React.FC<VSCodeDevContainerButtonProps> = ({
	userName,
	workspaceName,
	agentName,
	devContainerName,
	devContainerFolder,
	localWorkspaceFolder,
	localConfigFile,
}) => {
	const [loading, setLoading] = useState(false);

	return (
		<AgentButton
			disabled={loading}
			onClick={() => {
				setLoading(true);
				API.getApiKey()
					.then(({ key }) => {
						const query = new URLSearchParams({
							owner: userName,
							workspace: workspaceName,
							url: location.origin,
							token: key,
							devContainerName,
							devContainerFolder,
							localWorkspaceFolder,
							localConfigFile,
						});
						if (agentName) {
							query.set("agent", agentName);
						}

						location.href = withNewVSCodeWindow(
							`vscode-insiders://coder.coder-remote/openDevContainer?${query.toString()}`,
						);
					})
					.catch((ex) => {
						console.error(ex);
					})
					.finally(() => {
						setLoading(false);
					});
			}}
		>
			<ExternalImage src="/icon/code-insiders.svg" alt="" />
			{DisplayAppNameMap.vscode_insiders}
		</AgentButton>
	);
};
