import Editor, { loader } from "@monaco-editor/react";
import * as monaco from "monaco-editor";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";
import CssWorker from "monaco-editor/language/css/css.worker?worker";
import HtmlWorker from "monaco-editor/language/html/html.worker?worker";
import JsonWorker from "monaco-editor/language/json/json.worker?worker";
import TsWorker from "monaco-editor/language/typescript/ts.worker?worker";
import { useEffect } from "react";
import { MONOSPACE_FONT_FAMILY } from "#/theme/constants";
import { useTheme } from "#/theme/context";
import { getMonacoTheme } from "#/theme/monaco";

// Monaco locates its core editor worker with a bare
// `new URL("editorWebWorkerMain.js", import.meta.url)`. Vite treats that as a
// static asset rather than a worker entry, so it ships the unbundled module
// (inlined as a data: URL) and the worker fails to import its relative
// dependencies. Building every worker with Vite's `?worker` suffix bundles
// each one with its dependencies. Once `getWorker` is defined Monaco uses it
// for the language workers too, so it must cover their labels as well.
globalThis.MonacoEnvironment = {
	getWorker(_workerId, label) {
		switch (label) {
			case "json":
				return new JsonWorker();
			case "css":
			case "scss":
			case "less":
				return new CssWorker();
			case "html":
			case "handlebars":
			case "razor":
				return new HtmlWorker();
			case "typescript":
			case "javascript":
				return new TsWorker();
			default:
				return new EditorWorker();
		}
	},
};

loader.config({ monaco });

export type MonacoEditorProps = {
	value?: string;
	path?: string;
	onChange?: (value: string) => void;
};

// Monaco exposes the keybinding service only as a private field, so we describe
// the shape we use instead of reaching for `any`.
type StandaloneKeybindingService = {
	addDynamicKeybinding(
		commandId: string,
		keybinding: number,
		handler: () => void,
	): void;
};

type EditorWithKeybindingService = monaco.editor.IStandaloneCodeEditor & {
	readonly _standaloneKeybindingService: StandaloneKeybindingService;
};

export const MonacoEditor: React.FC<MonacoEditorProps> = ({
	onChange,
	value,
	path,
}) => {
	const theme = useTheme();

	useEffect(() => {
		document.fonts.ready
			.then(() => {
				// Ensures that all text is measured properly.
				// If this isn't done, there can be weird selection issues.
				monaco.editor.remeasureFonts();
			})
			.catch(() => {
				// Not a biggie!
			});

		monaco.editor.defineTheme("min", getMonacoTheme(theme.mode));
	}, [theme]);

	return (
		<Editor
			value={value}
			theme="vs-dark"
			options={{
				automaticLayout: true,
				fontFamily: MONOSPACE_FONT_FAMILY,
				fontSize: 14,
				wordWrap: "on",
				padding: {
					top: 16,
					bottom: 16,
				},
			}}
			path={path}
			onChange={(newValue) => {
				if (onChange && newValue !== undefined) {
					onChange(newValue);
				}
			}}
			onMount={(editor) => {
				// This jank allows for Ctrl + Enter to work outside the editor.
				// We use this keybind to trigger a build.
				(
					editor as EditorWithKeybindingService
				)._standaloneKeybindingService.addDynamicKeybinding(
					"-editor.action.insertLineAfter",
					monaco.KeyMod.CtrlCmd | monaco.KeyCode.Enter,
					() => {},
				);

				editor.updateOptions({
					theme: "min",
				});
			}}
		/>
	);
};
