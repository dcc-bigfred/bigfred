import { useCallback } from "react";
import { useTranslation } from "react-i18next";

import { ApiError } from "../api/client";

/** Returns a function that turns a failed API call into text for the user. */
export function useApiErrorText(): (err: unknown) => string {
  const { t } = useTranslation("errors");
  return useCallback(
    (err) => {
      if (!(err instanceof ApiError)) return t("network");
      return (
        t(err.code as "unknown", { defaultValue: "" }) ||
        t("unknown", { code: err.code })
      );
    },
    [t],
  );
}
