import { useState } from "react";
import { CommentableDiffViewer } from "./CommentableDiffViewer";
import { parseDiffString } from "./parseDiff";

type PatchDiffViewerProps = Omit<
	React.ComponentProps<typeof CommentableDiffViewer>,
	"parsedFiles"
> & { patch: string | undefined; identity: readonly (string | undefined)[] };

/** Renders a patch with metadata scoped to its source and expansion capability. */
export const PatchDiffViewer: React.FC<PatchDiffViewerProps> = ({
	identity,
	...props
}) => (
	<ParsedPatch
		key={JSON.stringify([identity, props.patch, Boolean(props.getFileQuery)])}
		{...props}
	/>
);

const ParsedPatch: React.FC<Omit<PatchDiffViewerProps, "identity">> = ({
	patch,
	...props
}) => {
	// CodeView hydrates this metadata in place; never reuse it for a new patch.
	// A partial patch key cannot identify the hidden lines after hydration.
	const [files] = useState(() =>
		parseDiffString(patch, { cacheHighlighting: !props.getFileQuery }),
	);
	return <CommentableDiffViewer {...props} parsedFiles={files} />;
};
