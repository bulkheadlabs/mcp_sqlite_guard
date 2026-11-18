package redact

import "regexp"

// The patterns live in this one file so they can be kept in sync with the
// llm-gateway redaction rules. Order matters: secrets run first so a token
// full of digits is not half-matched as a card or phone number.

// A secret pattern either replaces the whole match, or keeps capture group 1
// (a "Bearer " or "api_key=" prefix) and replaces the rest. It runs only when
// the lower-cased text contains one of its needles: a cheap prefilter, since
// most cells hold no secrets.
type secretPattern struct {
	re         *regexp.Regexp
	keepPrefix bool
	needles    []string
}

var secretPatterns = []secretPattern{
	// Authorization: Bearer <token>
	{
		re:         regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
		keepPrefix: true,
		needles:    []string{"bearer"},
	},
	// api_key=..., "apiKey": "...", token: ..., password=...
	{
		re:         regexp.MustCompile(`(?i)(\b(?:api[_-]?key|access[_-]?token|auth[_-]?token|refresh[_-]?token|token|secret|client[_-]?secret|password|passwd)\b["']?\s*[:=]\s*["']?)[^\s"'&,;}]+`),
		keepPrefix: true,
		needles:    []string{"key", "token", "secret", "passw"},
	},
	// OpenAI / Anthropic style keys: sk-..., sk-ant-..., sk-proj-...
	{re: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{10,}`), needles: []string{"sk-"}},
	// Stripe keys and webhook secrets.
	{re: regexp.MustCompile(`\b(?:[spr]k_(?:live|test)|whsec)_[A-Za-z0-9_]{10,}`), needles: []string{"_live_", "_test_", "whsec_"}},
	// GitHub tokens.
	{re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), needles: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}},
	// Slack tokens.
	{re: regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), needles: []string{"xox"}},
	// AWS access key ids.
	{re: regexp.MustCompile(`\bA(?:KIA|SIA)[0-9A-Z]{16}\b`), needles: []string{"akia", "asia"}},
}

// Email addresses are found by scanning around each '@' (see emails in
// redact.go): local part [A-Za-z0-9._%+-], domain labels [A-Za-z0-9-]
// separated by dots, and a final label of at least two letters.

// Numbers run only on short windows of the text made of the characters
// below, so the regexes never scan prose.
const numberChars = "0123456789 +().-"

var (
	// 13-19 digits, optionally separated by single spaces or dashes; a match
	// is only replaced when isCard accepts its digits (brand range + Luhn).
	cardPattern = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)

	// International: + then 8-15 digits with optional separators.
	intlPhonePattern = regexp.MustCompile(`\+\d(?:[ .()-]{0,2}\d){7,14}`)

	// North American: (415) 555-0100, 415-555-0100, 415.555.0100.
	usPhonePattern = regexp.MustCompile(`(?:\(\d{3}\)\s?|\b\d{3}[-. ])\d{3}[-. ]\d{4}\b`)
)
