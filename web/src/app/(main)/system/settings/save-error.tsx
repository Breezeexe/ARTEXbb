import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";

// Exact, value-free validation messages from the settings endpoints. Never
// render arbitrary error bodies for write-only fields: they can echo the input.
const publicReasons = new Set([
  "the proxy check URL must be an http:// or https:// URL with a host and no credentials, at most 2048 bytes",
  "proxy address is not a valid URL",
  "proxy address is missing a host",
  "proxy address is missing a scheme (use http://, https://, or socks5://)",
  "unsupported proxy scheme (use http, https, or socks5)",
  "invalid proxy pool entry: a label is required",
  "invalid proxy pool entry: the address does not parse as a URL",
  "invalid proxy pool entry: a proxy address has no path, query or fragment",
  "invalid proxy pool entry: the address has no host",
  "invalid proxy pool entry: the port must be between 1 and 65535",
  "a proxy pool entry with this address already exists",
  "the active proxy pool entry cannot be disabled or deleted",
  "proxy pool entry not found",
  "invalid DNSLog configuration",
  "DNSLog requires one HTTP(S) server URL without credentials, query or fragment",
  "DNSLog requires a callback domain (not an IP address)",
  "invalid DNSLog token",
  "re-enter or clear the token when changing the DNSLog server",
]);

export function privateSaveError(error: unknown): Error {
  if (!(error instanceof ApiError)) return new Error(t("request failed"));
  let reason = t("request failed");
  if (error.status === 403) reason = t("Denied");
  if (error.status === 400) reason = t("Invalid request");
  if (error.status === 503) reason = t("please retry later");
  if (publicReasons.has(error.message)) reason = error.message;
  return new Error(t("{reason} (HTTP {status})", { reason, status: error.status }));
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
