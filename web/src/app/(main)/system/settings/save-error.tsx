import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";

// Server error bodies can echo a rejected value. For write-only fields, use
// the status rather than turning a masked input into visible text.
export function privateSaveError(error: unknown): Error {
  if (!(error instanceof ApiError)) return new Error(t("request failed"));
  let reason = t("request failed");
  if (error.status === 403) reason = t("Denied");
  if (error.status === 400) reason = t("Invalid request");
  return new Error(`${reason} (HTTP ${error.status})`);
}

type SaveErrorProps = {
  error: Error | null;
  current?: string | boolean;
  onRetry?: () => void;
  retryDisabled?: boolean;
};

export function SaveError({ error, current, onRetry, retryDisabled }: SaveErrorProps) {
  if (!error) return null;
  let active = current;
  if (typeof active === "boolean") active = active ? t("Enabled") : t("Disabled");
  return (
    <div role="alert" className="flex items-center justify-between gap-3 text-destructive text-sm">
      <div className="wrap-anywhere">
        <p>{t("Save failed: {error}", { error: error.message })}</p>
        {active && <p className="text-muted-foreground">{t("Current config: {name}", { name: active })}</p>}
      </div>
      {onRetry && (
        <Button type="button" variant="outline" size="sm" disabled={retryDisabled} onClick={onRetry}>
          {t("Retry")}
        </Button>
      )}
    </div>
  );
}
