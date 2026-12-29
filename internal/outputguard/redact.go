// Package outputguard protects text crossing the workspace's display, model
// and persistence boundaries. Credential records must be projected to IDs at
// their source: a string without a label is not necessarily recognizable.
package outputguard

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/sourceintel"
)

// ErrSensitive is safe for control flow. It never contains the rejected input.
var ErrSensitive = errors.New("content may contain credentials")

// Explicit credentials do not need to look random or meet a minimum length.
// Use horizontal whitespace here: an empty example heading must not consume
// the following line. A cookie/header can contain several credentials.
var (
	// Keep an ordinary sentence-case Markdown heading from being interpreted
	// as an HTTP Basic credential by the general-purpose scanner.
	basicHeading  = regexp.MustCompile(`(?m)^#{1,6}[ \t]+[Bb]asic[ \t]+([a-z]+(?:[ \t]+[a-z]+)*)[ \t]*\r?$`)
	escapedToken  = regexp.MustCompile(`\S*%[[:xdigit:]]{2}\S*`)
	percentEscape = regexp.MustCompile(`%[[:xdigit:]]{2}`)
	unicodeEscape = regexp.MustCompile(`\\u[[:xdigit:]]{4}`)
	authHeader    = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|(?:set-)?cookie)[ \t]*[:=][ \t]*[^\r\n]+`)
	namedValue    = regexp.MustCompile(`(?i)\b((?:(?:password|passwd|pwd|api[_-]?key|(?:client[_-]?)?secret|(?:(?:auth|access|refresh|id)[_-]?)?token|session[_-]?id|sid|authorization|cookie|device[_-]?code)["']?[ \t]*[:=]|session[ \t]*=)[ \t]*)("(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|\[REDACTED\]|[^\s"&']+)`)
)

// Redact is for unstructured text. Never apply it to serialized response
// objects: redact individual strings before marshaling instead.
func Redact(text string) string {
	if text == "" {
		return ""
	}
	// Decode one token at a time: an unrelated literal percent is not a
	// malformed URL, and a sensitive URL must not erase the audit fields.
	if strings.Contains(text, "%") {
		text = escapedToken.ReplaceAllStringFunc(text, func(token string) string {
			decoded := percentEscape.ReplaceAllStringFunc(token, func(code string) string {
				value, _ := url.PathUnescape(code)
				return value
			})
			if decoded != token && redactPlain(decoded) != decoded {
				return "[REDACTED]"
			}
			return token
		})
	}
	return redactProse(text)
}

func redactProse(text string) string {
	out := redactPlain(text)
	if out != text && strings.Contains(text, "#") {
		if prose := basicHeading.ReplaceAllString(text, "$1"); prose != text && redactPlain(prose) == prose {
			return text
		}
	}
	return out
}

func redactPlain(text string) string {
	if text == "" {
		return ""
	}
	if strings.ContainsAny(text, ":=") {
		text = authHeader.ReplaceAllString(text, "$1: [REDACTED]")
		text = namedValue.ReplaceAllString(text, "${1}[REDACTED]")
	}
	return sourceintel.RedactSecrets(text)
}

// SensitiveRecord checks a whole diagnostic payload, including historical
// credential results and JSON with escaped keys. The caller must omit it in
// full, not store a syntactically damaged partial object.
func SensitiveRecord(raw string) bool {
	if raw == "" {
		return false
	}
	if strings.Contains(raw, `\u`) {
		raw = unicodeEscape.ReplaceAllStringFunc(raw, func(code string) string {
			r, _ := strconv.ParseUint(code[2:], 16, 16)
			return string(rune(r))
		})
	}
	// Tool arguments can themselves be strings inside JSON or SSE records.
	raw = strings.ReplaceAll(raw, `\"`, `"`)
	return strings.Contains(raw, "save_task_credential") ||
		strings.Contains(raw, `"task_credentials"`) ||
		Redact(raw) != raw
}

// PrivateActivity also recognizes unlabelled results of retired tools.
func PrivateActivity(tool, text string) bool {
	return tool == "save_task_credential" || tool == "list_task_credentials" || SensitiveRecord(text)
}

// ActivityText covers both the live activity stream and lazy-loaded history.
// Legacy credential results contained unlabelled values, so the tool identity
// itself is sufficient to suppress them. Preserve empty lazy-load fields.
func ActivityText(tool, text string) string {
	if text == "" {
		return ""
	}
	if PrivateActivity(tool, text) {
		return "[Private activity content omitted]"
	}
	return text
}
