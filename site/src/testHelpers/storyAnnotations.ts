import { setProjectAnnotations } from "@storybook/react-vite";
import { beforeAll } from "vitest";
import * as previewAnnotations from "../../.storybook/preview";

// Import before calling `composeStories` so composed stories get the preview
// decorators.
const annotations = setProjectAnnotations([previewAnnotations]);

beforeAll(annotations.beforeAll);
