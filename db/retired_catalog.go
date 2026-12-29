package db

import (
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
)

// These are reserved catalog identities, not substrings of user-defined names.
// Keep historical ledgers independent of the catalog.
var retiredModules = []string{"azure_tenant", "credshed", "dehashed", "ipneighbor", "legba", "medusa", "ntlm", "trajan"}

// PostgreSQL btrim defaults to just U+0020. Supply the Unicode White_Space
// characters explicitly so restored names match strings.TrimSpace as well.
const catalogWhitespace = " \t\n\v\f\r\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

var retiredCatalogNames = func() []string {
	names := slices.Clone(retiredBuiltinSkillNames)
	for _, module := range retiredModules {
		names = append(names, strings.ReplaceAll(module, "_", "-"))
	}
	return append(names, "credential-collection", "password-cracking", "password-recovery",
		"credential-brute-forcing", "credential-brute-force", "password-spraying",
		"adjacent-network-discovery", "internal-network-discovery", "cloud-tenant-enumeration",
		"internal-authentication-discovery", "internal-network-scan", "active-directory-audit",
		"credential-dumping", "credential-harvesting", "credential-theft", "credential-capture",
		"forced-authentication", "ntlm-relay", "pivoting", "network-pivoting", "lateral-movement",
		"persistence", "establish-persistence", "reverse-shell", "revshell",
		"edr-bypass", "edr-evasion", "endpoint-protection-bypass", "defense-evasion")
}()

// Directory names use hyphens; custom tool keys use underscores. Use the same
// canonical identity for both, including restored SQL visibility and gap rows.
func RetiredCatalogName(name string) bool {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-")
	return slices.Contains(retiredCatalogNames, name)
}

// Templates and old skill documents have no structured capability field.
// Recognize explicit workflow labels and references, not individual words like
// password, network, cloud, Kubernetes or login. This is not a command evaluator.
// Group 1 captures the label, group 2 a module and group 3 an executable.
var retiredWorkflow = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])(` +
	`ad-network-audit|cloud-k8s-audit|credentials?[ _-]+(?:collection|harvesting|stuffing|dumping|theft|capture)|` +
	`(?:collect|harvest|dump|extract|capture|steal)[ _-]+(?:credentials?|passwords?)|` +
	`passwords?[ _-]+(?:cracking|recovery|spraying)|(?:crack|recover|spray)[ _-]+passwords?|` +
	`(?:passwords?|credentials?)[ _-]+brute[ _-]?forc(?:e|ing)|brute[ _-]?forc(?:e|ing)[ _-]+(?:passwords?|credentials?|logins?)|` +
	`(?:adjacent|internal)[ _-]+(?:ip|network)[ _-]+(?:discovery|enumeration|scan(?:ning)?)|` +
	`(?:discover|scan|enumerate)[ _-]+(?:the[ _-]+)?(?:internal|adjacent)[ _-]+(?:networks?|hosts?|ips?)|` +
	`cloud[ _-]+tenant[ _-]+enumeration|enumerate[ _-]+cloud[ _-]+tenants?|` +
	`internal[ _-]+(?:authentication|auth)[ _-]+discovery|lateral[ _-]+movement|kerberoasting|` +
	`active[ _-]+directory[ _-]+(?:audit|inventory)|(?:kubernetes|k8s)[ _-]+cluster[ _-]+audit|` +
	`(?:edr|endpoint[ _-]+protection)[ _-]+(?:bypass(?:[ _-]+re)?|evasion)|(?:bypass|evade)[ _-]+(?:edr|endpoint[ _-]+protection)|` +
	`defen[cs]e[ _-]+evasion|(?:network[ _-]+)?pivoting|(?:establish|install|gain|maintain)[ _-]+persistence|` +
	`reverse[ _-]+shells?|revshell|forced[ _-]+authentication|ntlm[ _-]+relay|` +
	`подбор паролей|сбор уч[её]тных данных|сканирование внутренней сети|` +
	`обход защиты рабочих станций|обход edr|закрепление в системе|захват уч[её]тных данных|` +
	`(` + strings.Join(retiredModules, "|") + `)|` +
	`(arp-scan|arping|netdiscover|hashcat|ncrack|hydra|impacket-[\w-]+)(?:\.exe)?` +
	`)(?:$|[^\pL\pN_-])`)

// Only ignore explicit negative wording, not the rest of the document.
// In particular an appended prohibition must not hide an older active recipe.
var retiredBoundary = regexp.MustCompile(`(?i)credential collection or brute forcing,\s+adjacent-IP expansion,\s+cloud-tenant\s+enumeration,\s+and internal-authentication discovery are not available in this\s+fork\.`)

var retiredModuleRef = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])(` + strings.Join(retiredModules, "|") + `)(?:$|[^\pL\pN_-])`)
var bbotCommand = regexp.MustCompile(`(?i)^\s*(?:[^\s]*[/\\])?bbot(?:\.exe)?(?:\s|$)`)

var dottedSuffix = regexp.MustCompile(`^\.[\pL\pN]`)
var negativePrefix = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])(?:no|never|avoid|forbid|deny|do not|must not|don't|запрещено)(?:\s+(?:perform|use|allow|enable|run|execute|invoke))?\s+(?:[\w-]+ *, *)*$`)
var negativeModulePrefix = regexp.MustCompile(strings.TrimSuffix(negativePrefix.String(), "$") + `(?:(?:the\s+)?(?:bbot\s+)?modules?[:\s]+(?:[\w-]+ *, *)*)?$`)

// One pass across all label types keeps mixed prohibitions together. Only
// parallel terms inherit denial; a new clause starts its own decision.
var catalogListJoin = regexp.MustCompile(`(?i)^ *(?:, *|,? *(?:and|or) +(?:(?:perform|use|enable|run|execute|invoke) +)?)$`)
var moduleUse = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])(?:use|enable) +$`)
var moduleInvocation = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])(?:(?:run|execute|invoke) +|(?:bbot +modules?|--?m(?:odules)?)[ :=]+(?:[\w-]+ *, *)*)$`)

// Group 1 excludes both separators. Reuse the trailing separator so a
// prohibition cannot mask a second, positive instruction in the same line.
func activeReference(text string) bool {
	denied := false
	for start := 0; start < len(text); {
		match := retiredWorkflow.FindStringSubmatchIndex(text[start:])
		if match == nil {
			return false
		}
		begin := start + match[2]
		if match[6] >= 0 && dottedSuffix.MatchString(text[start+match[3]:]) {
			// A dotted hostname or library name is not an executable.
			start += match[3]
			denied = false
			continue
		}
		prefix := text[:begin]
		modules := match[4] >= 0
		negative := negativePrefix
		if modules {
			negative = negativeModulePrefix
		}
		denied = negative.MatchString(prefix) || (denied && catalogListJoin.MatchString(text[start:begin]))
		// "Use NTLM" can describe a protocol, not an instruction to run a module.
		if !denied && (!modules || moduleInvocation.MatchString(prefix) ||
			(!strings.EqualFold(text[begin:start+match[3]], "ntlm") && moduleUse.MatchString(prefix))) {
			return true
		}
		start += match[3]
	}
	return false
}

func RetiredCatalogWorkflow(text string) bool {
	if text == "" {
		return false
	}
	// Normalize prose for comparison only. Keep the saved spelling and all
	// punctuation, including clause boundaries, intact.
	text = strings.Join(strings.Fields(text), " ")
	if RetiredCatalogName(text) || strings.Contains(text, "Use discovered secrets / credentials for next steps") {
		return true
	}
	text = retiredBoundary.ReplaceAllString(text, "")
	return activeReference(text)
}

// A tool can be advertised under an MCP-qualified name, a custom key, or a
// restored description. Match whole keys; a similar key is not a retired tool.
var ErrRetiredCatalogTool = errors.New("retired tool is not available in the catalog")

// RetiredCatalogSchema inspects decoded values, never property names. JSON
// escapes are syntax, not a way to hide workflow wording. Invalid schemas are
// unavailable; callers with an omitted optional schema supply their {} default.
func RetiredCatalogSchema(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return true
	}
	switch value.(type) {
	case map[string]any, bool:
		return retiredCatalogJSONValue(value, true)
	default:
		return true
	}
}

func retiredCatalogJSONValue(value any, schema bool) bool {
	switch v := value.(type) {
	case string:
		return RetiredCatalogWorkflow(v)
	case map[string]any:
		for key, item := range v {
			// A storage-mode enum is data, not a tool name. Keep checking
			// every other choice, including explicit workflow labels.
			if choices, ok := item.([]any); schema && key == "enum" && ok {
				for _, choice := range choices {
					if choice != "persistence" && retiredCatalogJSONValue(choice, true) {
						return true
					}
				}
				continue
			}
			if retiredCatalogJSONValue(item, schema) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if retiredCatalogJSONValue(item, schema) {
				return true
			}
		}
	}
	return false
}

func retiredToolKey(key string) bool {
	switch strings.ReplaceAll(strings.TrimSpace(key), "_", "-") {
	case "save-task-credential", "john", "hashcat", "hydra", "ncrack", "netdiscover", "arp-scan", "arping",
		"impacket", "python3-impacket", "nfs-common", "mount.nfs", "showmount", "nfsstat", "rpcbind", "rpcinfo":
		return true
	}
	return RetiredCatalogName(key)
}

func RetiredCatalogTool(key, description, spec string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if qualified, ok := strings.CutPrefix(key, "mcp__"); ok {
		// MCP qualification does not escape separators in server names.
		// No component may shadow a reserved identity.
		if slices.ContainsFunc(strings.Split(qualified, "__"), retiredToolKey) {
			return true
		}
	}
	if retiredToolKey(key) || RetiredCatalogWorkflow(description) {
		return true
	}
	// Only pair a command with its arguments. A schema property and a
	// mention of BBOT in unrelated documentation do not select a module.
	if retiredModuleRef.MatchString(spec) {
		if strings.HasPrefix(strings.TrimSpace(spec), "[") && bbotCommand.MatchString(description) {
			return true
		}
		var exec struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(spec), &exec) == nil && bbotCommand.MatchString(exec.Command) {
			return true
		}
	}
	if spec != "" {
		var value any
		return json.Unmarshal([]byte(spec), &value) != nil || retiredCatalogJSONValue(value, false)
	}
	return false
}

// Command is an executable field, not prose: e.g. a person's name in
// documentation is not evidence that the retired executable is installed.
func retiredExecutable(command string) bool {
	executable := path.Base(strings.ReplaceAll(strings.TrimSpace(command), `\`, "/"))
	return RetiredCatalogTool(executable, "", "")
}

func retiredMCPServer(name, command string, args []byte) bool {
	return retiredExecutable(command) || RetiredCatalogTool(name, command, string(args))
}

// RetiredCatalogExec checks the same execution spec for catalog reads, writes
// and editor previews. Do not treat prose fields as executable names.
func RetiredCatalogExec(key, description string, spec json.RawMessage) bool {
	var fields struct {
		Command string `json:"command"`
	}
	if len(spec) > 0 && json.Unmarshal(spec, &fields) == nil {
		// Unlike an MCP command, the custom command template may contain
		// arguments. Match the leading word, without interpreting shell syntax.
		if words := strings.Fields(fields.Command); len(words) != 0 && retiredExecutable(words[0]) {
			return true
		}
	}
	return RetiredCatalogTool(key, description, string(spec))
}

// Preserve saved versions verbatim; do not activate a stale positive instruction
// from an old checkout. Never silently drop the rest of an operator's policy.
func activeCatalogPrompt(text string) string {
	text = strings.ReplaceAll(text, "subdomains / services / endpoints / fingerprints / credentials and any asset",
		"subdomains / services / endpoints / fingerprints and any asset")
	text = strings.ReplaceAll(text, " (source the identity or credential from another surface)", "")
	text = strings.ReplaceAll(text, " (source the identity or credential elsewhere)", "")
	if !RetiredCatalogWorkflow(text) {
		return text
	}
	return "This saved prompt refers to a retired workflow. Stop and request operator review."
}
