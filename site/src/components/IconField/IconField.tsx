import { cn } from "cn";
import { lazy, Suspense, use, useId, useState } from "react";
import { ChevronDownIcon as AnimatedChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button } from "#/components/Button/Button";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Label } from "#/components/Label/Label";
import { Loader } from "#/components/Loader/Loader";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";

const EmojiPicker = lazy(() => import("./EmojiPicker"));

// Emoji values are code point file paths such as "/emojis/1f524.png", which
// don't name the image, so the preview names it after the emoji, falling back
// to the emoji character. Other icon URLs are already readable in the input.
const emojiAltText = (src: string): string => {
	const match = /^\/emojis\/([\da-f-]+)\.png$/.exec(src);
	if (!match) {
		return "";
	}
	const codePoints = match[1].split("-").map((hex) => Number.parseInt(hex, 16));
	// The value is user-editable, so reject anything String.fromCodePoint throws on.
	if (!codePoints.every((cp) => cp <= 0x10ffff)) {
		return "";
	}
	return String.fromCodePoint(...codePoints);
};

// Emoji names come from the picker's data, which is too large to bundle with
// every form that has an icon field.
let emojiLabelLoader:
	| Promise<(value: string) => string | undefined>
	| undefined;
const loadEmojiLabel = () => {
	emojiLabelLoader ??= import("./emojiData").then(
		(module) => module.emojiLabel,
		() => () => undefined,
	);
	return emojiLabelLoader;
};

const IconPreview: React.FC<{ src: string }> = ({ src }) => {
	const emoji = emojiAltText(src);
	// Chrome and NVDA announce an alt of only an emoji as an unlabeled graphic.
	const alt = emoji && (use(loadEmojiLabel())(src) ?? emoji);

	return (
		<ExternalImage
			alt={alt}
			src={src}
			className="max-w-full object-contain"
			onError={(event) => {
				event.currentTarget.style.display = "none";
			}}
			onLoad={(event) => {
				event.currentTarget.style.display = "inline";
			}}
		/>
	);
};

type IconFieldProps = Omit<React.ComponentProps<"input">, "type"> & {
	label?: React.ReactNode;
	error?: boolean;
	helperText?: React.ReactNode;
	onPickEmoji: (value: string) => void;
};

export const IconField: React.FC<IconFieldProps> = ({
	id: idProp,
	value,
	label = "Icon",
	error,
	helperText,
	disabled,
	className,
	onPickEmoji,
	...inputProps
}) => {
	if (typeof value !== "string" && typeof value !== "undefined") {
		throw new Error(`Invalid icon value "${typeof value}"`);
	}

	const generatedId = useId();
	const id = idProp ?? generatedId;
	const errorId = `${id}-error`;
	const helperId = `${id}-helper`;
	const [open, setOpen] = useState(false);
	const stringValue = value ?? "";
	const hasIcon = stringValue !== "";

	return (
		<div className="flex w-full flex-col gap-2">
			{label ? (
				<Label htmlFor={id} className="text-sm">
					{label}
				</Label>
			) : null}
			<InputGroup>
				<InputGroupInput
					{...inputProps}
					id={id}
					value={stringValue}
					disabled={disabled}
					aria-invalid={error}
					aria-describedby={
						helperText ? (error ? errorId : helperId) : undefined
					}
					className={cn("min-w-0 placeholder:text-content-disabled", className)}
					spellCheck={false}
				/>
				<InputGroupAddon align="inline-end" className="gap-1.5">
					{hasIcon && (
						<span className="flex size-5 items-center justify-center">
							<Suspense>
								<IconPreview src={stringValue} />
							</Suspense>
						</span>
					)}
					<Popover open={open} onOpenChange={setOpen}>
						<PopoverTrigger asChild>
							<Button
								type="button"
								variant="subtle"
								size="sm"
								className="group h-7 gap-1"
								disabled={disabled}
								aria-label="Pick an emoji or icon"
							>
								Emoji
								<AnimatedChevronDownIcon />
							</Button>
						</PopoverTrigger>
						<PopoverContent
							side="bottom"
							align="end"
							className="w-min"
							// The popover is portaled in the DOM but still a React child of
							// InputGroupAddon, whose click handler focuses the text input.
							// Stop clicks here so the emoji picker keeps focus.
							onClick={(event) => event.stopPropagation()}
						>
							<Suspense fallback={<Loader />}>
								<EmojiPicker
									onEmojiSelect={(picked) => {
										onPickEmoji(picked);
										setOpen(false);
									}}
									// oxlint-disable-next-line jsx-a11y/no-autofocus -- Opening the emoji picker places focus in its search field.
									autoFocus
								/>
							</Suspense>
						</PopoverContent>
					</Popover>
				</InputGroupAddon>
			</InputGroup>
			{helperText ? (
				<span
					id={error ? errorId : helperId}
					className={cn(
						"text-xs",
						error ? "text-content-destructive" : "text-content-secondary",
					)}
				>
					{helperText}
				</span>
			) : null}

			{/*
      - This component takes a long time to load (easily several seconds), so we
      don't want to wait until the user actually clicks the button to start loading.
      Unfortunately, React doesn't provide an API to start warming a lazy component,
      so we just have to sneak it into the DOM, which is kind of annoying, but means
      that users shouldn't ever spend time waiting for it to load.
      - Except we don't do it when running tests, because it would make them
      slower anyway. */}
			{process.env.NODE_ENV !== "test" && (
				<div className="sr-only" aria-hidden="true" inert>
					<Suspense>
						<EmojiPicker onEmojiSelect={() => {}} />
					</Suspense>
				</div>
			)}
		</div>
	);
};
