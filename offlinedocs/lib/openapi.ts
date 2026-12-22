import { createOpenApiDataLoader, createOpenApiRenderBody } from "@coder/docs-next/openapi";
import { OPENAPI_DATA_ID } from "../scripts/sync-helpers.mjs";

export const renderApiReference = createOpenApiRenderBody(
  createOpenApiDataLoader(process.cwd(), () => OPENAPI_DATA_ID),
);
