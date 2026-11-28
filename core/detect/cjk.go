package detect

// Secrets named in Chinese, Japanese or Korean prose — 密码：786kih, 密碼是
// hunter2, token 为 abc123 — adapted from Magpie's CJK rules (Copyright (c)
// 2026 yetone, MIT License). Nothing in code is called 密码, so a value after
// such a name is taken without a code-style field around it.

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	cjkPasswordNames = []string{"密码", "密碼", "口令", "PIN码", "PIN碼", "安全码", "安全碼", "登录密码", "パスワード", "暗証番号", "비밀번호", "암호", "비번"}
	cjkTokenNames    = []string{"令牌", "访问令牌", "訪問令牌", "トークン", "토큰"}
	cjkSecretNames   = []string{"密钥", "秘钥", "私钥", "密鑰", "祕鑰", "秘鑰", "金鑰", "凭证", "憑證", "凭据", "シークレット", "秘密鍵", "비밀키"}

	cjkRe = func() *regexp.Regexp {
		var names []string
		for _, n := range append(append(append([]string{}, cjkPasswordNames...), cjkTokenNames...), cjkSecretNames...) {
			names = append(names, regexp.QuoteMeta(n))
		}
		// a CJK name, an optional copula or colon, then the value
		return regexp.MustCompile(`(` + strings.Join(names, "|") + `)(?:[ \t]*(?:[为為是は는은이가:：=]|就是|是：)[ \t]*[:：]?)?[ \t]*["'“「]?([^\s，。、；;,"'“”「」（）()<>【】]+)`)
	}()
	// an English name before 为, 為, 是 or ：, as a Chinese message has it:
	// apikey 为 …, token 是 …, API Key：…
	cjkEnRe       = regexp.MustCompile(`(?i)\b(password|passwd|pwd|token|api[ _-]?key|access[ _-]?key|secret[ _-]?key|secret|key)[ \t]*(?:[为為是]|就是)[ \t]*[:：]?[ \t]*["'“「]?([^\s，。、；;,"'“”「」（）()<>【】]+)|(?i)\b(password|passwd|pwd|token|api[ _-]?key|access[ _-]?key|secret[ _-]?key|secret|key)[ \t]*：[ \t]*["'“「]?([^\s，。、；;,"'“”「」（）()<>【】]+)`)
	quantityUnits = []string{"位", "比特", "字节", "字節", "个", "個", "次", "秒", "毫秒", "分钟", "分鐘", "小时", "小時", "天", "年", "bit", "byte", "ms"}
)

func cjkFindings(s string) []Finding {
	var out []Finding
	if hasCJK(s) {
		for _, m := range cjkRe.FindAllStringSubmatchIndex(s, -1) {
			name := s[m[2]:m[3]]
			kind := KindSecret
			if contains(cjkPasswordNames, name) {
				kind = KindPassword
			} else if contains(cjkTokenNames, name) {
				kind = KindToken
			}
			if f, ok := cjkValue(s, name, m[4], m[5], kind); ok {
				out = append(out, f)
			}
		}
	}
	if strings.ContainsAny(s, "为為是：") {
		for _, m := range cjkEnRe.FindAllStringSubmatchIndex(s, -1) {
			n0, n1, v0, v1 := m[2], m[3], m[4], m[5]
			if n0 < 0 {
				n0, n1, v0, v1 = m[6], m[7], m[8], m[9]
			}
			name := strings.ToLower(s[n0:n1])
			kind := KindSecret
			switch {
			case strings.HasPrefix(name, "pass") || name == "pwd":
				kind = KindPassword
			case name == "token":
				kind = KindToken
			case strings.HasPrefix(name, "api"):
				kind = KindAPIKey
			}
			if f, ok := cjkValue(s, s[n0:n1], v0, v1, kind); ok {
				out = append(out, f)
			}
		}
	}
	return out
}

func cjkValue(s, name string, a, b int, kind string) (Finding, bool) {
	// a sentence's closing stop is not the value's
	for b > a && strings.ContainsRune(".!?！？。", lastRune(s[a:b])) {
		b -= len(string(lastRune(s[a:b])))
	}
	v := s[a:b]
	if len(v) < 4 || !notAVariable(v) || commonPlaceholder(v) || pathValue(v) || urlValue(v) || versionRe.MatchString(v) || timestampRe.MatchString(v) {
		return Finding{}, false
	}
	if hasCJK(v) {
		return Finding{}, false // 密码是什么 — a question, not a password
	}
	conf := High
	digitsOnly := strings.Trim(v, "0123456789") == ""
	switch {
	case kind == KindPassword:
		if !(lettersAndDigits(v) || hasSymbol(v)) {
			conf = Medium
		}
	case digitsOnly:
		// 密钥为12231241 is a key; 密钥为 2048 位 is a size
		after := strings.TrimLeft(s[b:], " \t")
		for _, u := range quantityUnits {
			if strings.HasPrefix(after, u) {
				return Finding{}, false
			}
		}
		if len(v) < 6 {
			return Finding{}, false
		}
		conf = Medium
	case !(lettersAndDigits(v) || len(v) >= 16):
		return Finding{}, false
	}
	return Finding{Start: a, End: b, Kind: kind, Rule: "cjk-field", Field: name, Confidence: conf, Detector: "rules"}, true
}

func hasCJK(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return r >= 0x2E80 && unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	}) >= 0
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func lastRune(s string) rune {
	r := []rune(s)
	if len(r) == 0 {
		return 0
	}
	return r[len(r)-1]
}
