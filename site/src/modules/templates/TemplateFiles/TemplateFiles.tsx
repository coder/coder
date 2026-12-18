import { cn } from "cn";
import set from "lodash/set";
import { EditIcon } from "lucide-react";
import { useCallback, useMemo, useRef } from "react";
import { Link as RouterLink } from "react-router";
import { SyntaxHighlighter } from "#/components/SyntaxHighlighter/SyntaxHighlighter";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import type { FileTree } from "#/utils/filetree";
import type { TemplateVersionFiles } from "#/utils/templateVersion";
import { getTemplateFileIcon } from "./TemplateFileIcon";
import { TemplateFileTree } from "./TemplateFileTree";

type TemplateFilesProps = {
	organizationName: string;
	templateName: string;
	versionName: string;
	currentFiles: TemplateVersionFiles;
	/**
	 * Files used to compare with current files
	 */
	baseFiles?: TemplateVersionFiles;
};

export const TemplateFiles: React.FC<TemplateFilesProps> = ({
	organizationName,
	templateName,
	versionName,
	currentFiles,
	baseFiles,
}) => {
	const getLink = useLinks();
	const fileRefs = useRef(new Map<string, HTMLDivElement>());

	const fileInfo = useCallback(
		(filename: string) => {
			const value = currentFiles[filename].trim();
			const previousValue = baseFiles ? baseFiles[filename]?.trim() : undefined;
			const hasDiff = previousValue && value !== previousValue;

			return {
				value,
				previousValue,
				hasDiff,
			};
		},
		[baseFiles, currentFiles],
	);

	const fileTree: FileTree = useMemo(() => {
		const tree: FileTree = {};
		for (const filename of Object.keys(currentFiles)) {
			const info = fileInfo(filename);
			set(tree, filename.split("/"), info.value);
		}
		return tree;
	}, [fileInfo, currentFiles]);

	const versionLink = `${getLink(
		linkToTemplate(organizationName, templateName),
	)}/versions/${versionName}`;

	return (
		<div>
			<div className="flex items-start gap-8">
				{/* top-28 (112px) is a sum of nav height (72px) and TemplateLayout's LinkTabs' mb-10 (40px) */}
				<div className="sticky top-28 max-h-[calc(100vh-8rem)] w-60 shrink-0 overflow-auto rounded-lg border border-surface-quaternary py-1">
					<TemplateFileTree
						fileTree={fileTree}
						onSelect={(path: string) => {
							location.hash = path;
							fileRefs.current.get(path)?.scrollIntoView({
								behavior: "smooth",
								block: "start",
							});
						}}
						Label={({ path, filename, isFolder }) => {
							if (isFolder) {
								return filename;
							}

							const hasDiff = fileInfo(path).hasDiff;
							return (
								<span className={cn(hasDiff && "text-content-warning")}>
									{filename}
								</span>
							);
						}}
					/>
				</div>

				<div
					className="flex min-w-0 flex-1 flex-col gap-4"
					data-testid="template-files-content"
				>
					{Object.keys(currentFiles)
						.sort((a, b) => a.localeCompare(b))
						.map((filename) => {
							const TemplateFileIcon = getTemplateFileIcon(filename);
							const info = fileInfo(filename);

							return (
								<div
									key={filename}
									id={filename}
									ref={(element) => {
										if (!element) return;
										fileRefs.current.set(filename, element);
										return () => {
											fileRefs.current.delete(filename);
										};
									}}
									className="overflow-hidden rounded-lg border border-surface-quaternary"
								>
									<header className="flex items-center gap-2 border-b border-surface-quaternary px-4 py-2 text-sm">
										<div className="flex items-center gap-2">
											<TemplateFileIcon className="text-content-secondary size-icon-xs" />
											<span
												className={cn({
													"text-content-warning": info.hasDiff,
												})}
											>
												{filename}
											</span>
										</div>

										<div className="ml-auto">
											<RouterLink
												to={`${versionLink}/edit?path=${filename}`}
												className="flex items-center gap-1 text-sm no-underline text-content-secondary hover:text-content-primary"
											>
												<EditIcon className="text-inherit size-icon-xs" />
												Edit
											</RouterLink>
										</div>
									</header>
									<SyntaxHighlighter
										filename={filename}
										language={getLanguage(filename)}
										value={info.value}
										compareWith={info.previousValue}
									/>
								</div>
							);
						})}
				</div>
			</div>
		</div>
	);
};

// Everything else is inferred from the file extension by the highlighter.
const getLanguage = (filename: string) => {
	// Dockerfile can be like images/Dockerfile or Dockerfile.java
	if (filename.includes("Dockerfile")) {
		return "dockerfile";
	}
	return undefined;
};
