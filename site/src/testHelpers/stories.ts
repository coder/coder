import { setProjectAnnotations } from "@storybook/react-vite";
import * as previewAnnotations from "../../.storybook/preview";

// Applies the Storybook preview decorators, parameters and hooks to stories
// composed with `composeStories` in unit tests. Import before composing.
setProjectAnnotations(previewAnnotations);
