package detect

// Portions of the credential formats and value checks in this package are
// adapted from Magpie's internal/redact (https://github.com/yetone/magpie),
// Copyright (c) 2026 yetone, MIT License. See third_party/MAGPIE_LICENSE.

import (
	"regexp"
	"strings"
)

const (
	alnum   = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	tokenCh = alnum + "_-"
)

// formatRule finds a credential by its own shape (a vendor prefix, a PEM
// armor, a JWT): no field name is needed around it.
type formatRule struct {
	id      string
	kind    string
	re      *regexp.Regexp
	markers []string // a cheap precheck: one of these is in any text it matches
	bound   string   // characters that may not touch the value on either side
	ok      func(v string) bool
	at      func(s string, a, b int) bool
	conf    Confidence
}

var formatRules = []formatRule{
	{id: "private-key", kind: KindPrivateKey, markers: []string{"PRIVATE KEY"},
		re: regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----[\s\S]+?-----END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)},
	// OpenAI, Anthropic, OpenRouter, DeepSeek, Moonshot, DashScope… all use sk-
	{id: "sk-key", kind: KindAPIKey, markers: []string{"sk-"}, bound: tokenCh, ok: notASlug,
		re: regexp.MustCompile(`sk-(?:ant-(?:api\d\d-|admin\d\d-)?|proj-|or-v1-|or-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`)},
	{id: "relay-sk-key", kind: KindAPIKey, markers: []string{"_sk_"}, bound: tokenCh, ok: lettersAndDigits,
		re: regexp.MustCompile(`[a-z]{2,4}_sk_[A-Za-z0-9_-]{20,}`)},
	{id: "ark-key", kind: KindAPIKey, markers: []string{"ark-"}, bound: tokenCh, ok: lettersAndDigits,
		re: regexp.MustCompile(`ark-[A-Za-z0-9][A-Za-z0-9_-]{15,}`)},
	{id: "github-token", kind: KindToken, markers: []string{"gh", "github_pat_"}, bound: tokenCh,
		re: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}`)},
	{id: "gitlab-token", kind: KindToken, markers: []string{"glpat-", "glptt-", "gldt-"}, bound: tokenCh,
		re: regexp.MustCompile(`gl(?:pat|ptt|dt)-[A-Za-z0-9_-]{20,}`)},
	{id: "google-api-key", kind: KindAPIKey, markers: []string{"AIza"}, bound: tokenCh,
		re: regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`)},
	{id: "google-oauth-secret", kind: KindSecret, markers: []string{"GOCSPX-"}, bound: tokenCh,
		re: regexp.MustCompile(`GOCSPX-[A-Za-z0-9_-]{28}`)},
	{id: "google-oauth-token", kind: KindToken, markers: []string{"ya29."}, bound: tokenCh,
		re: regexp.MustCompile(`ya29\.[0-9A-Za-z_-]{20,}`)},
	{id: "slack-token", kind: KindToken, markers: []string{"xox"}, bound: tokenCh,
		re: regexp.MustCompile(`xox[abposre]-[0-9A-Za-z-]{10,}`)},
	{id: "slack-webhook", kind: KindSecret, markers: []string{"hooks.slack.com"},
		re: regexp.MustCompile(`hooks\.slack\.com/services/(T[A-Z0-9]+/B[A-Z0-9]+/[A-Za-z0-9]{16,})`)},
	{id: "stripe-key", kind: KindAPIKey, markers: []string{"_live_", "_test_"}, bound: tokenCh,
		re: regexp.MustCompile(`(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{20,}`)},
	{id: "stripe-webhook-secret", kind: KindSecret, markers: []string{"whsec_"}, bound: tokenCh,
		re: regexp.MustCompile(`whsec_[A-Za-z0-9+/=]{24,}`)},
	{id: "aws-access-key-id", kind: KindAPIKey, markers: []string{"AKIA", "ASIA"}, bound: alnum,
		re: regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`)},
	{id: "alibaba-access-key-id", kind: KindAPIKey, markers: []string{"LTAI"}, bound: alnum,
		re: regexp.MustCompile(`LTAI[A-Za-z0-9]{12,24}`)},
	{id: "tencent-secret-id", kind: KindAPIKey, markers: []string{"AKID"}, bound: alnum,
		re: regexp.MustCompile(`AKID[A-Za-z0-9]{32}`)},
	{id: "vendor-token", kind: KindAPIKey, bound: tokenCh,
		markers: []string{"hf_", "gsk_", "xai-", "npm_", "pypi-", "dop_v1_", "SG.", "lin_api_", "sbp_", "shpat_", "shpca_", "shppa_", "shpss_", "ntn_", "PMAK-", "dp.pt.", "ATATT3", "glc_", "key-"},
		re:      regexp.MustCompile(`hf_[A-Za-z0-9]{30,}|gsk_[A-Za-z0-9]{40,}|xai-[A-Za-z0-9]{40,}|npm_[A-Za-z0-9]{36}|pypi-[A-Za-z0-9_-]{50,}|dop_v1_[a-f0-9]{64}|SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}|lin_api_[A-Za-z0-9]{40}|sbp_[a-f0-9]{40}|shp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}|ntn_[A-Za-z0-9]{40,}|PMAK-[a-f0-9]{24}-[a-f0-9]{34}|dp\.pt\.[A-Za-z0-9]{40,}|ATATT3[A-Za-z0-9_=-]{50,}|glc_[A-Za-z0-9+/=]{32,}|key-[0-9a-f]{32}`)},
	{id: "age-secret-key", kind: KindPrivateKey, markers: []string{"AGE-SECRET-KEY-"}, bound: alnum,
		re: regexp.MustCompile(`AGE-SECRET-KEY-1[0-9A-Z]{58}`)},
	// Cloudflare's scannable token prefixes and Origin CA keys
	{id: "cloudflare-token", kind: KindAPIKey, markers: []string{"cfut_", "cfat_", "cfk_", "cfoat_", "v1.0-"}, bound: tokenCh,
		re: regexp.MustCompile(`cf(?:ut|at|k|oat)_[A-Za-z0-9_-]{40,}|v1\.0-[A-Za-z0-9]{16,}-[A-Za-z0-9]{40,}`)},
	// Zhipu (BigModel) keys: 32 hex, a dot, 16 letters and digits
	{id: "zhipu-key", kind: KindAPIKey, markers: []string{"."}, bound: tokenCh + ".",
		re: regexp.MustCompile(`[0-9a-f]{32}\.[A-Za-z0-9]{16}`), ok: lettersAndDigits},
	{id: "telegram-bot-token", kind: KindToken, markers: []string{":AA"}, bound: tokenCh + ":",
		re: regexp.MustCompile(`[0-9]{8,10}:AA[A-Za-z0-9_-]{33}`)},
	{id: "jwt", kind: KindToken, markers: []string{"eyJ"}, bound: tokenCh,
		re: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	// a bearer credential wherever it is written: curl -H "Authorization: Bearer …"
	{id: "bearer", kind: KindToken, markers: []string{"earer", "EARER"},
		re: regexp.MustCompile(`(?i)\bbearer[ \t]+([A-Za-z0-9._~+/-]{16,}=*)`), ok: notAVariable},
	// the password of scheme://user:password@host (Redis has no user); an
	// unencoded @ in the password is kept in it: the host follows the last @
	{id: "url-password", kind: KindPassword, markers: []string{"://"}, ok: notAVariable, at: hiddenInURL,
		re: regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s:@/?#"'<>]*:([^\s/?#"'<>]+)@`)},
	// curl -u user:password, sshpass -p password, mysql -ppassword
	{id: "cli-password", kind: KindPassword, markers: []string{"-u", "-p"}, ok: notAVariable,
		re: regexp.MustCompile(`(?:\bcurl\b[^\n]*?\s(?:-u|--user)[ \t]+["']?[^\s:"']+:([^\s"']+)|\bsshpass[ \t]+-p[ \t]*["']?([^\s"']+)|\bmysql(?:dump|admin)?\b[^\n]*?\s-p["']?([^\s"'-][^\s"']*))`)},
}

// Rules is the deterministic rule-based detector: credential formats, field
// assignments (password=…, "apiKey": "…", Authorization: …) and secrets named
// in Chinese/Japanese/Korean prose (密码：…).
type Rules struct{}

func (Rules) Name() string { return "rules" }

func (Rules) Detect(s string) ([]Finding, error) {
	var out []Finding
	for _, r := range formatRules {
		out = append(out, r.find(s)...)
	}
	out = append(out, fieldFindings(s)...)
	out = append(out, cjkFindings(s)...)
	out = append(out, piiFindings(s)...)
	return out, nil
}

func (r formatRule) find(s string) []Finding {
	if len(r.markers) > 0 && !containsAny(s, r.markers) {
		return nil
	}
	var out []Finding
	for _, m := range r.re.FindAllStringSubmatchIndex(s, -1) {
		a, b := m[0], m[1]
		// the value is the first group that matched, when the pattern has groups
		for g := 1; g*2 < len(m); g++ {
			if m[g*2] >= 0 {
				a, b = m[g*2], m[g*2+1]
				break
			}
		}
		if b <= a {
			continue
		}
		if r.bound != "" && (a > 0 && strings.IndexByte(r.bound, s[a-1]) >= 0 || b < len(s) && strings.IndexByte(r.bound, s[b]) >= 0) {
			continue
		}
		if r.ok != nil && !r.ok(s[a:b]) {
			continue
		}
		if r.at != nil && !r.at(s, a, b) {
			continue
		}
		conf := r.conf
		if conf == 0 {
			conf = High
		}
		f := Finding{Start: a, End: b, Kind: r.kind, Rule: r.id, Confidence: conf, Detector: "rules"}
		switch r.id {
		case "url-password":
			if i := strings.Index(s[m[0]:a], "://"); i > 0 {
				f.Field = s[m[0]:m[0]+i] + " URL"
			}
		case "cli-password":
			f.Field = strings.Fields(s[m[0]:a])[0] + " password"
		}
		out = append(out, f)
	}
	return out
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
