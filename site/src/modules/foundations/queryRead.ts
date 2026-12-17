import type { UseQueryResult } from "react-query";

/** The data and the error of a query, as a view reads them. */
export type QueryRead<T> = Pick<UseQueryResult<T>, "data" | "error">;
