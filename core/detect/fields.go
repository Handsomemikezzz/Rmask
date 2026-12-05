package detect

// Field-assignment detection: a value is a secret because of the name it is
// assigned to (DB_PASSWORD=…, "apiKey": "…", Authorization: Bearer …,
// <password>…</password>, --token …). The secret-name vocabulary and the
// false-positive guards (code references, versions, timestamps, paths, plain
// keys such as sort_key) follow Magpie's internal/redact (Copyright (c) 2026
// yetone, MIT License). Unlike Magpie, which matches name and value with one
// regular expression, Rmask parses the value by its quoting so a value with
// characters outside a fixed set ($, ;, spaces in quotes) is masked whole
// instead of being cut short and partly leaked.

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const nameMarkers = `(?i:pass|pwd|pw\b|secret|token|key|credential|auth|cookie|session)`

var (
	// name, optional closing quote, separator. The name may be quoted ("…", '…',
	// \"…\" inside a JSON string) and is any run of identifier characters
	// with a secret's marker in it.
	assignRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.\-])(\\?["'` + "`" + `]?)([A-Za-z0-9_.\-]*` + nameMarkers + `[A-Za-z0-9_.\-]*)(\\?["'` + "`" + `]?)[ \t]*(:=|=>|=|:)[ \t]*`)
	// --password value (the = form is an assignment)
	flagRe = regexp.MustCompile(`(?:^|[\s"'])--([A-Za-z][A-Za-z0-9-]*` + nameMarkers + `[A-Za-z0-9-]*)[ \t]+`)
	// <password>value</password>
	xmlRe = regexp.MustCompile(`<([A-Za-z_][A-Za-z0-9_.:\-]*)>([^<>\r\n]{1,1000})</([A-Za-z_][A-Za-z0-9_.:\-]*)>`)
	// <string name="api_key">value</string>, <add key="Password" value="…"/>
	xmlNamedRe = regexp.MustCompile(`\b(?:name|key)=["']([A-Za-z0-9_.\-]+)["'][^<>\r\n]*?(?:>([^<>\r\n]{1,1000})<|\bvalue=)`)
	// - name: DB_PASSWORD \n  value: hunter2      (Kubernetes, Compose)
	// {"name": "DB_PASSWORD", "value": "hunter2"} (ECS task definitions)
	nameValueRe = regexp.MustCompile(`(?:\bname[ \t]*:[ \t]*["']?([A-Za-z0-9_.\-]+)["']?[ \t]*\r?\n[ \t]*-?[ \t]*value[ \t]*:[ \t]*|"name"[ \t]*:[ \t]*"([A-Za-z0-9_.\-]+)"[ \t]*,[ \t]*"value"[ \t]*:[ \t]*)`)
)

func fieldFindings(s string) []Finding {
	var out []Finding
	add := func(name string, a, b int, quoted bool, kind string, header bool) {
		if f, ok := fieldValue(s, name, a, b, quoted, kind, header); ok {
			out = append(out, f)
		}
	}

	for _, m := range assignRe.FindAllStringSubmatchIndex(s, -1) {
		name := s[m[4]:m[5]]
		cls, ok := classifyName(name)
		if !ok {
			continue
		}
		sep := s[m[8]:m[9]]
		p := m[1]
		if sep == "=" && p < len(s) && s[p] == '=' {
			continue // a comparison: password == …
		}
		// an opening quote with no closing one ("X-Api-Key: …" inside a curl
		// argument, or "password: must be set" in a message): only a value
		// that clearly looks like a credential is taken
		openOnly := m[3] > m[2] && m[7] == m[6]
		if sep == ":" && strings.HasPrefix(s[p:], "//") {
			continue // https://
		}
		a, b, quoted := parseValue(s, p, cls.header)
		// password: str = "…" (a type annotation, then the value)
		if !quoted && b > a && typeWords[strings.ToLower(s[a:b])] {
			rest := s[b:]
			t := strings.TrimLeft(rest, " \t")
			if strings.HasPrefix(t, "=") && !strings.HasPrefix(t, "==") {
				q := b + (len(rest) - len(t)) + 1
				for q < len(s) && (s[q] == ' ' || s[q] == '\t') {
					q++
				}
				a, b, quoted = parseValue(s, q, false)
			}
		}
		if f, ok := fieldValue(s, name, a, b, quoted, cls.kind, cls.header); ok && (!openOnly || f.Confidence == High) {
			out = append(out, f)
		}
	}

	for _, m := range flagRe.FindAllStringSubmatchIndex(s, -1) {
		name := s[m[2]:m[3]]
		cls, ok := classifyName(name)
		if !ok || m[1] >= len(s) || s[m[1]] == '-' {
			continue
		}
		a, b, quoted := parseValue(s, m[1], false)
		add(name, a, b, quoted, cls.kind, false)
	}

	if strings.Contains(s, "</") {
		for _, m := range xmlRe.FindAllStringSubmatchIndex(s, -1) {
			open, close := s[m[2]:m[3]], s[m[6]:m[7]]
			if open != close {
				continue
			}
			cls, ok := classifyName(open)
			if !ok {
				continue
			}
			a, b := trimSpaceRange(s, m[4], m[5])
			add(open, a, b, true, cls.kind, false)
		}
	}

	if strings.Contains(s, "name=") || strings.Contains(s, "key=") {
		for _, m := range xmlNamedRe.FindAllStringSubmatchIndex(s, -1) {
			name := s[m[2]:m[3]]
			cls, ok := classifyName(name)
			if !ok {
				continue
			}
			if m[4] >= 0 {
				a, b := trimSpaceRange(s, m[4], m[5])
				add(name, a, b, true, cls.kind, false)
				continue
			}
			a, b, quoted := parseValue(s, m[1], false)
			add(name, a, b, quoted, cls.kind, false)
		}
	}

	if strings.Contains(s, "value") {
		for _, m := range nameValueRe.FindAllStringSubmatchIndex(s, -1) {
			var name string
			if m[2] >= 0 {
				name = s[m[2]:m[3]]
			} else {
				name = s[m[4]:m[5]]
			}
			cls, ok := classifyName(name)
			if !ok {
				continue
			}
			a, b, quoted := parseValue(s, m[1], false)
			add(name, a, b, quoted, cls.kind, false)
		}
	}
	return out
}

func trimSpaceRange(s string, a, b int) (int, int) {
	for a < b && (s[a] == ' ' || s[a] == '\t') {
		a++
	}
	for b > a && (s[b-1] == ' ' || s[b-1] == '\t') {
		b--
	}
	return a, b
}

// parseValue reads the value that starts at s[p]: a quoted string up to its
// closing quote on the same line, a header's value to the end of its line, or
// a bare value up to whitespace or a delimiter. It returns the value's range
// without its quotes.
func parseValue(s string, p int, header bool) (a, b int, quoted bool) {
	if p >= len(s) {
		return p, p, false
	}
	// a quoted value: "…", '…', `…`, or \"…\" inside a JSON string
	q := s[p]
	esc := false
	if q == '\\' && p+1 < len(s) && (s[p+1] == '"' || s[p+1] == '\'') {
		esc, q = true, s[p+1]
	}
	if q == '"' || q == '\'' || q == '`' {
		start := p + 1
		if esc {
			start = p + 2
		}
		for i := start; i < len(s); i++ {
			c := s[i]
			if c == '\n' || c == '\r' {
				return p, p, false // unterminated
			}
			if esc {
				if c == '\\' && i+1 < len(s) && s[i+1] == q {
					return start, i, true
				}
				if c == '\\' && i+1 < len(s) && s[i+1] == '\\' {
					i++ // an escaped backslash inside the escaped string
				}
				continue
			}
			if c == '\\' && q != '\'' {
				i++ // an escaped character
				continue
			}
			if c == q {
				return start, i, true
			}
		}
		return p, p, false
	}

	if header {
		// Authorization: Bearer <token> / Cookie: a=b; c=d — to the line's end
		end := p
		for end < len(s) && s[end] != '\n' && s[end] != '\r' && s[end] != '"' && s[end] != '\'' && !(s[end] == '\\' && end+1 < len(s) && strings.IndexByte(`nrt"'`, s[end+1]) >= 0) {
			end++
		}
		a, b = trimSpaceRange(s, p, end)
		// skip an authorization scheme; the credential is what follows it
		if sp := strings.IndexAny(s[a:b], " \t"); sp > 0 {
			scheme := strings.ToLower(s[a : a+sp])
			switch scheme {
			case "bearer", "basic", "token", "digest", "bot", "apikey", "api-key", "key", "negotiate", "ntlm", "hmac", "aws4-hmac-sha256", "sso-key":
				a, b = trimSpaceRange(s, a+sp+1, b)
			}
		}
		return a, b, false
	}

	end := p
	for end < len(s) {
		c := s[end]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || strings.IndexByte("\"'`,;&)]}<>|", c) >= 0 {
			break
		}
		if c == '\\' && end+1 < len(s) && strings.IndexByte(`nrt"'\`, s[end+1]) >= 0 {
			break // \n inside a JSON string
		}
		end++
	}
	// a sentence's closing stop is not the value's
	for end > p && strings.IndexByte(".:", s[end-1]) >= 0 && (end == len(s) || s[end] == ' ' || s[end] == '\n' || s[end] == '\r') {
		end--
	}
	return p, end, false
}

// fieldValue validates the value at s[a:b], assigned to name, and makes the
// finding: placeholders, references, paths, versions, types and examples are
// not secrets.
func fieldValue(s, name string, a, b int, quoted bool, kind string, header bool) (Finding, bool) {
	return rateFieldValue(s, name, a, b, quoted, kind, header, false)
}

// KeyedValue rates an entire decoded value using its field name as context.
// Both offsets refer to value, including any quotes or control characters
// that are part of the value itself.
func KeyedValue(name, value string) (Finding, bool) {
	if !utf8.ValidString(name) || !utf8.ValidString(value) {
		return Finding{}, false
	}
	cls, ok := classifyName(name)
	if !ok {
		return Finding{}, false
	}
	f, ok := rateFieldValue(value, name, 0, len(value), true, cls.kind, cls.header, true)
	if ok {
		f.Field = name
	}
	return f, ok
}

func rateFieldValue(s, name string, a, b int, quoted bool, kind string, header, decoded bool) (Finding, bool) {
	if b <= a || b-a > 4096 {
		return Finding{}, false
	}
	v := s[a:b]
	if !notAVariable(v) || commonPlaceholder(v) || pathValue(v) || urlValue(v) || versionRe.MatchString(v) || timestampRe.MatchString(v) {
		return Finding{}, false
	}
	if !decoded && strings.ContainsAny(v, "\n\r") {
		return Finding{}, false
	}
	if !quoted && (codeReference(v) || strings.ContainsAny(v, "([") || b < len(s) && (s[b] == '(' || s[b] == '[')) {
		return Finding{}, false
	}
	if !decoded && strings.IndexFunc(v, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	}) >= 0 {
		return Finding{}, false // prose, not a credential
	}
	f := Finding{Start: a, End: b, Kind: kind, Rule: "field", Field: strings.Trim(name, `-$@"'\`), Detector: "rules"}
	n := len(v)
	switch {
	case header:
		if n < 8 || !(hasDigit(v) || hasSymbol(v)) {
			return Finding{}, false
		}
		f.Confidence = High
	case kind == KindPassword:
		if n < 3 || !quoted && n < 4 {
			return Finding{}, false
		}
		if strings.ContainsAny(v, " \t") && !hasDigit(v) {
			return Finding{}, false // "the one we use" is a sentence
		}
		if lettersAndDigits(v) || hasSymbol(v) {
			f.Confidence = High
		} else {
			f.Confidence = Medium // a word or a PIN under a password's name
		}
	default:
		if n < 8 || strings.ContainsAny(v, " \t") {
			return Finding{}, false
		}
		switch {
		case lettersAndDigits(v):
			f.Confidence = High
		case n >= 16 && (hasSymbol(v) || hasUpper(v) && hasLower(v)):
			f.Confidence = High
		case n >= 12 && hasUpper(v) && hasLower(v):
			f.Confidence = Medium
		case n >= 20 && strings.Trim(v, "0123456789") == "":
			f.Confidence = Medium
		default:
			return Finding{}, false
		}
	}
	return f, true
}

// ---- names ----------------------------------------------------------------

type nameClass struct {
	kind   string
	header bool
}

var headerNames = map[string]string{
	"authorization": KindToken, "proxy-authorization": KindToken,
	"cookie": KindSecret, "set-cookie": KindSecret,
}

// modifiers are words that, after a secret's word, make the field about the
// secret rather than the secret itself: password_min_length, token_type,
// secret_name, api_key_id, access_token_expires_at.
var modifiers = set("length", "len", "min", "max", "minimum", "maximum", "count", "ttl", "expiry", "expires", "expire",
	"expiration", "exp", "expired", "lifetime", "timeout", "age", "duration", "type", "types", "name", "names", "id", "ids",
	"url", "uri", "urls", "endpoint", "host", "path", "file", "filename", "files", "dir", "directory", "header", "headers",
	"field", "fields", "prefix", "suffix", "format", "mode", "enabled", "enable", "disabled", "required", "policy",
	"rule", "rules", "hint", "label", "placeholder", "version", "size", "limit", "limits", "regex", "pattern", "strategy",
	"provider", "method", "algorithm", "alg", "algo", "kind", "source", "ref", "env", "var", "variable", "location",
	"store", "storage", "manager", "reset", "changed", "updated", "created", "at", "is", "has", "use", "used",
	"usage", "budget", "encoding", "index", "idx", "schema", "input", "validator", "validation", "strength",
	"rotation", "generator", "help", "description", "desc", "title", "message", "error", "errors", "status",
	"retries", "attempts", "scope", "scopes", "audience", "issuer", "param", "parameter", "domain", "secure",
	"httponly", "samesite", "maxage", "length", "column", "col", "key", "keys", "map", "list", "set", "service",
	"server", "class", "handler", "middleware", "interceptor", "flow", "grant", "response", "request", "endpoint",
	"cache", "lock", "mutex", "pool", "store", "repository", "repo", "dao", "test", "tests", "spec", "mock", "fixture")

// plainKeyPrefixes make a NAME_KEY a plain key, not a secret: SORT_KEY, CACHE_KEY, PUBLIC_KEY.
var plainKeyPrefixes = set("sort", "cache", "public", "pub", "primary", "foreign", "partition", "hash", "range",
	"lookup", "map", "group", "unique", "idempotency", "dedup", "dedupe", "object", "hot", "short", "shortcut",
	"react", "item", "list", "redis", "routing", "row", "composite", "natural", "surrogate", "translation", "i18n",
	"label", "prompt", "storage", "s3", "bucket", "file", "path", "query", "search", "index", "join", "child", "parent",
	"next", "prev", "previous", "last", "first", "local", "global", "state", "store", "event", "message", "msg", "topic",
	"queue", "metric", "metrics", "trace", "span", "log", "config", "setting", "settings", "env", "feature", "flag",
	"field", "column", "attr", "attribute", "prop", "property", "meta", "metadata", "tag", "type", "kind", "name", "id")

// secretKeyPrefixes make a lower/camel case xxxKey a secret: apiKey, accessKey, signingKey.
var secretKeyPrefixes = set("api", "access", "secret", "private", "priv", "signing", "sign", "encryption", "encrypt",
	"master", "client", "app", "application", "license", "licence", "auth", "admin", "jwt", "hmac", "webhook", "account",
	"consumer", "subscription", "developer", "dev", "live", "prod", "production", "root", "shared", "aes", "crypto",
	"cipher", "session", "security", "sec", "service", "server", "write", "read", "deploy", "ingest", "sdk", "rest",
	"openai", "anthropic", "claude", "stripe", "aws", "gcp", "azure", "google", "gemini", "github", "gitlab", "slack",
	"sendgrid", "mailgun", "twilio", "firebase", "supabase", "deepseek", "moonshot", "kimi", "dashscope", "qwen",
	"zhipu", "glm", "groq", "mistral", "cohere", "pinecone", "algolia", "mapbox", "amap", "baidu", "tencent", "aliyun",
	"alibaba", "huawei", "volc", "volcengine", "ark", "minimax", "openrouter", "replicate", "huggingface", "hf",
	"vercel", "netlify", "cloudflare", "cf", "datadog", "dd", "sentry", "segment", "mixpanel", "amplitude", "brevo",
	"resend", "postmark", "paypal", "alipay", "wechat", "weixin", "wx", "feishu", "lark", "dingtalk", "notion", "linear")

// tokenPlainPrefixes make a xxx_token a non-secret: page_token, eos_token, max_token.
var tokenPlainPrefixes = set("page", "next", "continuation", "cursor", "pagination", "max", "min", "num", "total",
	"input", "output", "prompt", "completion", "stop", "special", "bos", "eos", "pad", "unk", "mask", "sep", "cls",
	"start", "end", "sync", "resume", "last", "first")

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// classifyName says whether a field called name holds a secret, and of what kind.
func classifyName(raw string) (nameClass, bool) {
	name := strings.Trim(raw, "-$@_.")
	if name == "" || len(name) > 80 {
		return nameClass{}, false
	}
	lname := strings.ToLower(name)
	if k, ok := headerNames[lname]; ok {
		return nameClass{kind: k, header: true}, true
	}
	words := splitWords(name)
	if len(words) == 0 {
		return nameClass{}, false
	}
	upper := !strings.ContainsFunc(name, unicode.IsLower)

	idx, kind := -1, ""
	for i := len(words) - 1; i >= 0 && idx < 0; i-- {
		w := words[i]
		switch {
		case w == "password" || w == "passwd" || w == "passphrase" || w == "pwd" || w == "pass" || w == "pw" ||
			strings.HasSuffix(w, "password") || strings.HasSuffix(w, "passwd") || strings.HasSuffix(w, "passphrase"):
			idx, kind = i, KindPassword
		case w == "token" || strings.HasSuffix(w, "token") && len(w) > 5 && !strings.HasSuffix(w, "tokentoken"):
			if i > 0 && tokenPlainPrefixes[words[i-1]] {
				return nameClass{}, false
			}
			idx, kind = i, KindToken
		case w == "secret" || strings.HasSuffix(w, "secret") && !strings.HasSuffix(w, "nosecret"):
			idx, kind = i, KindSecret
		case w == "credential" || w == "credentials" || strings.HasSuffix(w, "credential") || strings.HasSuffix(w, "credentials"):
			idx, kind = i, KindSecret
		case w == "apikey" || w == "accesskey" || w == "secretkey" || w == "privatekey" || w == "authkey" || w == "appkey" || w == "signingkey":
			idx, kind = i, KindAPIKey
		case w == "key":
			if i == 0 {
				if len(words) == 1 {
					return nameClass{kind: KindSecret}, true // a bare "key": only long random values pass
				}
				return nameClass{}, false
			}
			prev := words[i-1]
			if upper && !plainKeyPrefixes[prev] || secretKeyPrefixes[prev] {
				idx, kind = i, KindAPIKey
			} else {
				return nameClass{}, false
			}
		case w == "auth" && i == len(words)-1:
			idx, kind = i, KindSecret
		case (w == "session" || w == "sess") && i+1 < len(words) && (words[i+1] == "id" || words[i+1] == "key"):
			return nameClass{kind: KindToken}, true
		case w == "sessionid" || w == "sid" && len(words) == 1:
			return nameClass{kind: KindToken}, true
		case w == "cookie" && i == len(words)-1:
			idx, kind = i, KindSecret
		}
	}
	if idx < 0 {
		return nameClass{}, false
	}
	for _, w := range words[idx+1:] {
		if modifiers[w] {
			return nameClass{}, false
		}
	}
	if kind == KindAPIKey {
		hasAPI := false
		for _, w := range words {
			hasAPI = hasAPI || w == "api" || w == "apikey"
		}
		if !hasAPI {
			kind = KindSecret
		}
	}
	return nameClass{kind: kind}, true
}

// splitWords splits a name into lower-case words at separators and case
// changes: DB_PASSWORD → db password, apiKey → api key, APIKey → api key.
func splitWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || unicode.IsUpper(prev) && nextLower {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}
