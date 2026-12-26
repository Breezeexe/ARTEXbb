// Demo input checks mirror db/retired_catalog.go. The live catalog is filtered
// by the server; entries here never grant capabilities or classify commands.
const retiredModules = ["azure_tenant", "credshed", "dehashed", "ipneighbor", "legba", "medusa", "ntlm", "trajan"];
const retiredCatalogNames = new Set([
  "ad-network-audit",
  "cloud-k8s-audit",
  ...retiredModules.flatMap((name) => [name, name.replaceAll("_", "-")]),
  "credential-collection",
  "password-cracking",
  "password-recovery",
  "credential-brute-forcing",
  "credential-brute-force",
  "password-spraying",
  "adjacent-network-discovery",
  "internal-network-discovery",
  "cloud-tenant-enumeration",
  "internal-authentication-discovery",
]);

export function isRetiredCatalogName(name: string): boolean {
  return retiredCatalogNames.has(name.trim().toLowerCase());
}

function boundedAlternatives(patterns: string[], flags = "iu"): RegExp {
  return new RegExp(String.raw`(?:^|[^\p{L}\p{N}_-])(${patterns.join("|")})(?=$|[^\p{L}\p{N}_-])`, flags);
}

// Group 1 captures the label, group 2 a module and group 3 an executable.
const retiredWorkflow = boundedAlternatives(
  [
    "ad-network-audit|cloud-k8s-audit|credentials?[ _-]+(?:collection|harvesting|stuffing)",
    "(?:collect|harvest|dump|extract)[ _-]+(?:credentials?|passwords?)",
    "passwords?[ _-]+(?:cracking|recovery|spraying)|(?:crack|recover|spray)[ _-]+passwords?",
    "(?:passwords?|credentials?)[ _-]+brute[ _-]?forc(?:e|ing)|brute[ _-]?forc(?:e|ing)[ _-]+(?:passwords?|credentials?|logins?)",
    "(?:adjacent|internal)[ _-]+(?:ip|network)[ _-]+(?:discovery|enumeration|scan(?:ning)?)",
    "(?:discover|scan|enumerate)[ _-]+(?:the[ _-]+)?(?:internal|adjacent)[ _-]+(?:networks?|hosts?|ips?)",
    "cloud[ _-]+tenant[ _-]+enumeration|enumerate[ _-]+cloud[ _-]+tenants?",
    "internal[ _-]+(?:authentication|auth)[ _-]+discovery|lateral[ _-]+movement|kerberoasting",
    "active[ _-]+directory[ _-]+(?:audit|inventory)|(?:kubernetes|k8s)[ _-]+cluster[ _-]+audit",
    "подбор паролей|сбор уч[её]тных данных|сканирование внутренней сети",
    "(" + retiredModules.join("|") + ")",
    String.raw`(arp-scan|arping|netdiscover|hashcat|ncrack|hydra|impacket-[\w-]+)(?:\.exe)?`,
  ],
  "giu",
);
const retiredModuleRef = boundedAlternatives(retiredModules);
const bbotCommand = /^\s*(?:[^\s]*[/\\])?bbot(?:\.exe)?(?:\s|$)/i;
const retiredBoundary =
  /credential collection or brute forcing,\s+adjacent-IP expansion,\s+cloud-tenant\s+enumeration,\s+and internal-authentication discovery are not available in this\s+fork\./gi;

const negatedPrefix =
  /(?:^|[^\p{L}\p{N}_-])(?:no|never|avoid|forbid|deny|do not|must not|don't|запрещено)(?:\s+(?:perform|use|allow|enable|run|execute|invoke))?\s+(?:[\w-]+ *, *)*$/iu;
const negatedModulePrefix = new RegExp(
  String.raw`${negatedPrefix.source.slice(0, -1)}(?:(?:the\s+)?(?:bbot\s+)?modules?[:\s]+(?:[\w-]+ *, *)*)?$`,
  negatedPrefix.flags,
);

// Only parallel terms inherit denial; a new clause starts its own decision.
const catalogListJoin = /^ *(?:, *|,? *(?:and|or) +(?:(?:perform|use|enable|run|execute|invoke) +)?)$/i;
const moduleUse = /(?:^|[^\p{L}\p{N}_-])(?:use|enable) +$/iu;
const moduleInvocation =
  /(?:^|[^\p{L}\p{N}_-])(?:(?:run|execute|invoke) +|(?:bbot +modules?|--?m(?:odules)?)[ :=]+(?:[\w-]+ *, *)*)$/iu;

function hasActiveMatch(text: string): boolean {
  let denied = false;
  let end = 0;
  for (const match of text.matchAll(retiredWorkflow)) {
    if (match[3] !== undefined && /^\.[\p{L}\p{N}]/u.test(text.slice(match.index + match[0].length))) {
      end = match.index + match[0].length;
      denied = false;
      continue;
    }
    const modules = match[2] !== undefined;
    const negative = modules ? negatedModulePrefix : negatedPrefix;
    const start = match.index + match[0].length - match[1].length;
    const prefix = text.slice(0, start);
    denied = negative.test(prefix) || (denied && catalogListJoin.test(text.slice(end, start)));
    if (
      !denied &&
      (!modules || moduleInvocation.test(prefix) || (match[1].toLowerCase() !== "ntlm" && moduleUse.test(prefix)))
    )
      return true;
    end = match.index + match[0].length;
  }
  return false;
}

export function isRetiredCatalogWorkflow(text: string): boolean {
  const normalized = text.replace(/\p{White_Space}+/gu, " ").trim();
  if (isRetiredCatalogName(normalized) || normalized.includes("Use discovered secrets / credentials for next steps")) {
    return true;
  }
  const active = normalized.replace(retiredBoundary, "");
  return hasActiveMatch(active);
}

const retiredToolKeys = new Set([
  "save_task_credential",
  "john",
  "hashcat",
  "hydra",
  "ncrack",
  "netdiscover",
  "arp-scan",
  "arping",
  "impacket",
]);

export function isRetiredCatalogTool(name: string, description = "", spec = ""): boolean {
  const key = name
    .trim()
    .toLowerCase()
    .replace(/^mcp__.*?__/, "");
  if (retiredModuleRef.test(spec)) {
    if (spec.trimStart().startsWith("[") && bbotCommand.test(description)) return true;
    try {
      const exec = JSON.parse(spec);
      if (typeof exec?.command === "string" && bbotCommand.test(exec.command)) return true;
    } catch {
      // Non-JSON text is still checked as catalog prose below.
    }
  }
  return (
    retiredToolKeys.has(key) ||
    isRetiredCatalogName(key) ||
    isRetiredCatalogName(key.replaceAll("_", "-")) ||
    isRetiredCatalogWorkflow(description) ||
    isRetiredCatalogWorkflow(spec)
  );
}
