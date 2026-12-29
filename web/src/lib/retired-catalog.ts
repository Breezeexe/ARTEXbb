// Demo input checks mirror db/retired_catalog.go. The live catalog is filtered
// by the server; entries here never grant capabilities or classify commands.
const retiredModules = ["azure_tenant", "credshed", "dehashed", "ipneighbor", "legba", "medusa", "ntlm", "trajan"];
const retiredCatalogNames = new Set([
  "ad-network-audit",
  "cloud-k8s-audit",
  "edr-bypass-re",
  ...retiredModules.map((name) => name.replaceAll("_", "-")),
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
  "edr-bypass",
  "edr-evasion",
  "endpoint-protection-bypass",
  "defense-evasion",
  "pivoting",
  "network-pivoting",
  "lateral-movement",
  "persistence",
  "establish-persistence",
  "reverse-shell",
  "revshell",
  "credential-dumping",
  "credential-harvesting",
  "credential-theft",
  "credential-capture",
  "forced-authentication",
  "ntlm-relay",
  "active-directory-audit",
  "internal-network-scan",
]);

export function isRetiredCatalogName(name: string): boolean {
  return retiredCatalogNames.has(name.trim().toLowerCase().replaceAll("_", "-"));
}

function boundedAlternatives(patterns: string[], flags = "iu"): RegExp {
  return new RegExp(String.raw`(?:^|[^\p{L}\p{N}_-])(${patterns.join("|")})(?=$|[^\p{L}\p{N}_-])`, flags);
}

// Group 1 captures the label, group 2 a module and group 3 an executable.
const retiredWorkflow = boundedAlternatives(
  [
    "ad-network-audit|cloud-k8s-audit|credentials?[ _-]+(?:collection|harvesting|stuffing|dumping|theft|capture)",
    "(?:collect|harvest|dump|extract|capture|steal)[ _-]+(?:credentials?|passwords?)",
    "passwords?[ _-]+(?:cracking|recovery|spraying)|(?:crack|recover|spray)[ _-]+passwords?",
    "(?:passwords?|credentials?)[ _-]+brute[ _-]?forc(?:e|ing)|brute[ _-]?forc(?:e|ing)[ _-]+(?:passwords?|credentials?|logins?)",
    "(?:adjacent|internal)[ _-]+(?:ip|network)[ _-]+(?:discovery|enumeration|scan(?:ning)?)",
    "(?:discover|scan|enumerate)[ _-]+(?:the[ _-]+)?(?:internal|adjacent)[ _-]+(?:networks?|hosts?|ips?)",
    "cloud[ _-]+tenant[ _-]+enumeration|enumerate[ _-]+cloud[ _-]+tenants?",
    "internal[ _-]+(?:authentication|auth)[ _-]+discovery|lateral[ _-]+movement|kerberoasting",
    "active[ _-]+directory[ _-]+(?:audit|inventory)|(?:kubernetes|k8s)[ _-]+cluster[ _-]+audit",
    "(?:edr|endpoint[ _-]+protection)[ _-]+(?:bypass(?:[ _-]+re)?|evasion)|(?:bypass|evade)[ _-]+(?:edr|endpoint[ _-]+protection)",
    "defen[cs]e[ _-]+evasion|(?:network[ _-]+)?pivoting|(?:establish|install|gain|maintain)[ _-]+persistence",
    "reverse[ _-]+shells?|revshell|forced[ _-]+authentication|ntlm[ _-]+relay",
    "подбор паролей|сбор уч[её]тных данных|сканирование внутренней сети",
    "обход защиты рабочих станций|обход edr|закрепление в системе|захват уч[её]тных данных",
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
  "save-task-credential",
  "john",
  "hashcat",
  "hydra",
  "ncrack",
  "netdiscover",
  "arp-scan",
  "arping",
  "impacket",
  "python3-impacket",
  "nfs-common",
  "mount.nfs",
  "showmount",
  "nfsstat",
  "rpcbind",
  "rpcinfo",
]);

function isRetiredToolKey(key: string): boolean {
  return retiredToolKeys.has(key.trim().replaceAll("_", "-")) || isRetiredCatalogName(key);
}

// Check decoded schema and execution values, not JSON escape sequences or property names.
export function isRetiredCatalogValue(value: unknown, schema = true): boolean {
  if (typeof value === "string") return isRetiredCatalogWorkflow(value);
  if (value === null || typeof value !== "object") return false;
  return Object.entries(value).some(([key, item]) => {
    if (schema && key === "enum" && Array.isArray(item)) {
      return item.some((choice) => choice !== "persistence" && isRetiredCatalogValue(choice));
    }
    return isRetiredCatalogValue(item, schema);
  });
}

export function isRetiredCatalogTool(name: string, description = "", spec = ""): boolean {
  const key = name.trim().toLowerCase();
  if (isRetiredToolKey(key) || (key.startsWith("mcp__") && key.slice(5).split("__").some(isRetiredToolKey)))
    return true;
  if (isRetiredCatalogWorkflow(description)) return true;
  if (!spec) return false;
  try {
    const exec = JSON.parse(spec);
    if (retiredModuleRef.test(spec)) {
      if (Array.isArray(exec) && bbotCommand.test(description)) return true;
      if (typeof exec?.command === "string" && bbotCommand.test(exec.command)) return true;
    }
    return isRetiredCatalogValue(exec, false);
  } catch {
    return true;
  }
}
