package detect

// Personal information: phone numbers, e-mail addresses, identity numbers
// (Chinese resident ID, US SSN, passports) and bank card numbers, for Chinese
// and English text.
//
// A value is found by its own shape only when the shape is specific: a
// Chinese mobile number, an ID number with a real region and birth date, a
// card number with a card network's prefix that passes the Luhn check. Under a
// field that names it (mobile=…, "idCard": "…", 银行卡号：…) a looser shape is
// enough, so test data with a wrong check digit is still masked.

import (
	"regexp"
	"sort"
	"strings"
)

var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._%+-]*@(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,24}`)
	// 13800138000, 138 0013 8000, +86 138-0013-8000
	cnMobileRe = regexp.MustCompile(`(?:(?:\+|00)86[ -]?)?1[3-9]\d[ -]?\d{4}[ -]?\d{4}`)
	// +44 20 7946 0958, +8613800138000
	intlPhoneRe = regexp.MustCompile(`\+[1-9][0-9 ().-]{6,20}[0-9]`)
	// (415) 555-0132, 415-555-0132, 415.555.0132, +1 415 555 0132
	nanpRe = regexp.MustCompile(`(?:\+?1[ .-]?)?(?:\(([2-9]\d\d)\)[ .-]?|([2-9]\d\d)[ .-])([2-9]\d\d)[ .-]\d{4}`)
	cnIDRe = regexp.MustCompile(`\d{17}[\dXx]`)
	ssnRe  = regexp.MustCompile(`\d{3}-\d{2}-\d{4}`)
	cardRe = regexp.MustCompile(`\d{4}(?:[ -]\d{4}){2,3}(?:[ -]\d{1,3})?|\d{13,19}`)

	// any assigned name; piiName decides whether it names personal information
	piiAssignRe    = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.\-])(\\?["'` + "`" + `]?)([A-Za-z][A-Za-z0-9_.\-]{0,60})(\\?["'` + "`" + `]?)[ \t]*(:=|=>|=|:)[ \t]*`)
	piiNameMarkers = []string{"phone", "mobile", "tel", "cell", "fax", "msisdn", "ssn", "social", "passport", "card",
		"iban", "account", "acct", "identity", "national", "citizen", "resident", "idno", "id_no", "id-no", "idnum", "id_num"}

	cnPIINames = map[string]string{
		"手机号码": KindPhone, "手机号": KindPhone, "手机": KindPhone, "手機號碼": KindPhone, "手機": KindPhone,
		"移动电话": KindPhone, "电话号码": KindPhone, "联系电话": KindPhone, "电话": KindPhone, "電話": KindPhone,
		"座机": KindPhone, "联系方式": KindPhone,
		"身份证号码": KindIDNumber, "身份证号": KindIDNumber, "身份证": KindIDNumber, "身份證": KindIDNumber,
		"证件号码": KindIDNumber, "证件号": KindIDNumber, "护照号码": KindIDNumber, "护照号": KindIDNumber, "护照": KindIDNumber,
		"银行卡号": KindBankCard, "银行卡": KindBankCard, "銀行卡": KindBankCard, "信用卡号": KindBankCard, "信用卡": KindBankCard,
		"卡号": KindBankCard, "银行账号": KindBankCard, "银行账户": KindBankCard, "开户账号": KindBankCard,
	}
	cnPIIRe = func() *regexp.Regexp {
		names := make([]string, 0, len(cnPIINames))
		for n := range cnPIINames {
			names = append(names, n)
		}
		// longest first, so 手机号码 wins over 手机
		sort.Slice(names, func(i, j int) bool {
			return len(names[i]) > len(names[j]) || len(names[i]) == len(names[j]) && names[i] < names[j]
		})
		for i, n := range names {
			names[i] = regexp.QuoteMeta(n)
		}
		return regexp.MustCompile(`(` + strings.Join(names, "|") + `)(?:[ \t]*(?:[为為是:：=]|就是)[ \t]*[:：]?)?[ \t]*["'“「]?([^\s，。、；;,"'“”「」（）()<>【】]+)`)
	}()

	cnIDLoose   = regexp.MustCompile(`^(?:\d{17}[\dXx]|\d{15})$`)
	ssnLoose    = regexp.MustCompile(`^\d{3}-?\d{2}-?\d{4}$`)
	passportRe  = regexp.MustCompile(`^(?:[A-Za-z]{1,2}\d{6,9}|\d{9})$`)
	ibanRe      = regexp.MustCompile(`^[A-Z]{2}\d{2}(?: ?[A-Z0-9]){11,30}$`)
	cardLoose   = regexp.MustCompile(`^\d+(?:[ -]\d+)*$`)
	phoneLoose  = regexp.MustCompile(`^\+?\(?\d[\d ().-]*\d$`)
	phoneSepRun = regexp.MustCompile(`[ .-]{2,}`)
)

// cnRegions are the first two digits of a Chinese resident ID: the province.
var cnRegions = set("11", "12", "13", "14", "15", "21", "22", "23", "31", "32", "33", "34", "35", "36", "37", "41",
	"42", "43", "44", "45", "46", "50", "51", "52", "53", "54", "61", "62", "63", "64", "65", "71", "81", "82", "83", "91")

func piiFindings(s string) []Finding {
	var out []Finding
	add := func(a, b int, kind, rule string, conf Confidence) {
		out = append(out, Finding{Start: a, End: b, Kind: kind, Rule: rule, Confidence: conf, Detector: "rules"})
	}

	if strings.Contains(s, "@") {
		for _, m := range emailRe.FindAllStringIndex(s, -1) {
			a, b := m[0], m[1]
			if b < len(s) && (isAlnumByte(s[b]) || s[b] == '-' || s[b] == '_') {
				continue
			}
			if inURLAuthority(s, a) {
				continue // scheme://user:password@host, git@host in a URL
			}
			if b+1 < len(s) && s[b] == ':' && !isSpaceByte(s[b+1]) {
				continue // git@github.com:org/repo.git
			}
			add(a, b, KindEmail, "email", Medium)
		}
	}

	if hasDigitRun(s) {
		for _, m := range cnMobileRe.FindAllStringIndex(s, -1) {
			if digitBounded(s, m[0], m[1]) {
				add(m[0], m[1], KindPhone, "cn-mobile", Medium)
			}
		}
		if strings.Contains(s, "+") {
			for _, m := range intlPhoneRe.FindAllStringIndex(s, -1) {
				a, b := m[0], m[1]
				v := s[a:b]
				n := countDigits(v)
				if n < 8 || n > 15 || !digitBounded(s, a, b) || phoneSepRun.MatchString(v) {
					continue
				}
				if !strings.ContainsAny(v, " ().-") && n < 10 {
					continue // +12345678 is a number
				}
				add(a, b, KindPhone, "intl-phone", Medium)
			}
		}
		for _, m := range nanpRe.FindAllStringIndex(s, -1) {
			if digitBounded(s, m[0], m[1]) {
				add(m[0], m[1], KindPhone, "us-phone", Medium)
			}
		}
		for _, m := range cnIDRe.FindAllStringIndex(s, -1) {
			a, b := m[0], m[1]
			if !digitBounded(s, a, b) || !cnIDShape(s[a:b]) {
				continue
			}
			conf := Medium
			if cnIDChecksum(s[a:b]) {
				conf = High
			}
			add(a, b, KindIDNumber, "cn-id", conf)
		}
		for _, m := range cardRe.FindAllStringIndex(s, -1) {
			a, b := m[0], m[1]
			digits := stripSeparators(s[a:b])
			if !digitBounded(s, a, b) || !sameSeparator(s[a:b]) || !cardPrefix(digits) || !luhn(digits) || cnIDShape(digits) {
				continue
			}
			add(a, b, KindBankCard, "bank-card", Medium)
		}
	}
	if strings.Contains(s, "-") {
		for _, m := range ssnRe.FindAllStringIndex(s, -1) {
			if digitBounded(s, m[0], m[1]) && ssnValid(s[m[0]:m[1]]) {
				add(m[0], m[1], KindIDNumber, "ssn", Medium)
			}
		}
	}

	// named fields
	if containsAny(strings.ToLower(s), piiNameMarkers) {
		for _, m := range piiAssignRe.FindAllStringSubmatchIndex(s, -1) {
			name := s[m[4]:m[5]]
			kind, ok := piiName(name)
			if !ok {
				continue
			}
			p := m[1]
			if s[m[8]:m[9]] == ":" && strings.HasPrefix(s[p:], "//") {
				continue // tel://
			}
			a, b, _ := parseValue(s, p, false)
			if b > a && piiValue(kind, s[a:b]) {
				out = append(out, Finding{Start: a, End: b, Kind: kind, Rule: "pii-field", Field: strings.Trim(name, `-$@"'\`), Confidence: High, Detector: "rules"})
			}
		}
	}
	if hasCJK(s) {
		for _, m := range cnPIIRe.FindAllStringSubmatchIndex(s, -1) {
			name := s[m[2]:m[3]]
			a, b := m[4], m[5]
			for b > a && strings.ContainsRune(".!?！？。", lastRune(s[a:b])) {
				b -= len(string(lastRune(s[a:b])))
			}
			if kind := cnPIINames[name]; piiValue(kind, s[a:b]) {
				out = append(out, Finding{Start: a, End: b, Kind: kind, Rule: "pii-field", Field: name, Confidence: High, Detector: "rules"})
			}
		}
	}
	return out
}

// piiName says whether a field called name holds personal information, and
// which kind: mobile, phoneNumber, id_card, IDCardNo, ssn, bank_card, cardNo.
func piiName(name string) (string, bool) {
	words := splitWords(strings.Trim(name, "-$@_."))
	suffix := false
	for len(words) > 1 {
		switch words[len(words)-1] {
		case "number", "num", "no", "nr", "value", "val":
			words, suffix = words[:len(words)-1], true
			continue
		}
		break
	}
	if len(words) == 0 {
		return "", false
	}
	last := words[len(words)-1]
	prev := ""
	if len(words) > 1 {
		prev = words[len(words)-2]
	}
	switch last {
	case "phone", "mobile", "tel", "telephone", "cellphone", "mobilephone", "phonenumber", "fax", "msisdn", "cell":
		return KindPhone, true
	case "ssn", "passport", "idcard", "idno", "idnumber", "nric":
		return KindIDNumber, true
	case "iban", "bankcard", "cardno", "cardnumber":
		return KindBankCard, true
	case "card":
		switch prev {
		case "id", "identity", "citizen", "resident":
			return KindIDNumber, true
		case "", "bank", "credit", "debit", "payment":
			return KindBankCard, true
		}
	case "id":
		if suffix || prev == "national" || prev == "citizen" || prev == "resident" {
			return KindIDNumber, true
		}
	case "identity":
		return KindIDNumber, true
	case "security":
		if prev == "social" {
			return KindIDNumber, true
		}
	case "account", "acct":
		if suffix || prev == "bank" {
			return KindBankCard, true
		}
	}
	return "", false
}

// piiValue checks that a value under a named field has the shape of its kind.
func piiValue(kind, v string) bool {
	if v == "" || len(v) > 64 || IsPlaceholderToken(v) {
		return false
	}
	switch kind {
	case KindPhone:
		n := countDigits(v)
		return phoneLoose.MatchString(v) && n >= 7 && n <= 15 && !phoneSepRun.MatchString(v) && !timestampRe.MatchString(v)
	case KindIDNumber:
		return cnIDLoose.MatchString(v) || ssnLoose.MatchString(v) || passportRe.MatchString(v)
	case KindBankCard:
		if ibanRe.MatchString(v) {
			return true
		}
		n := countDigits(v)
		return cardLoose.MatchString(v) && n >= 12 && n <= 19
	}
	return false
}

func cnIDShape(v string) bool {
	if len(v) != 18 || !cnRegions[v[:2]] {
		return false
	}
	year := atoi(v[6:10])
	month, day := atoi(v[10:12]), atoi(v[12:14])
	if year < 1900 || year > 2099 || month < 1 || month > 12 || day < 1 {
		return false
	}
	days := [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	return day <= days[month]
}

func cnIDChecksum(v string) bool {
	weights := [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	sum := 0
	for i, w := range weights {
		sum += int(v[i]-'0') * w
	}
	return "10X98765432"[sum%11] == upperByte(v[17])
}

func upperByte(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 32
	}
	return c
}

func ssnValid(v string) bool {
	area, group, serial := v[0:3], v[4:6], v[7:11]
	return area != "000" && area != "666" && area[0] != '9' && group != "00" && serial != "0000"
}

// cardPrefix: the card networks' number ranges and lengths (Visa, Mastercard,
// American Express, UnionPay, Discover, JCB).
func cardPrefix(d string) bool {
	n := len(d)
	switch {
	case d[0] == '4':
		return n == 13 || n == 16 || n == 19
	case d[:2] == "34" || d[:2] == "37":
		return n == 15
	case d[0] == '5' && d[1] >= '1' && d[1] <= '5', d[0] == '2' && d[1] >= '2' && d[1] <= '7':
		return n == 16
	case d[:2] == "62":
		return n >= 16 && n <= 19
	case d[:4] == "6011" || d[:2] == "65":
		return n >= 16 && n <= 19
	case d[:2] == "35":
		return n >= 16 && n <= 19
	}
	return false
}

func luhn(d string) bool {
	sum := 0
	for i := 0; i < len(d); i++ {
		x := int(d[len(d)-1-i] - '0')
		if i%2 == 1 {
			x *= 2
			if x > 9 {
				x -= 9
			}
		}
		sum += x
	}
	return sum%10 == 0
}

// digitBounded: the match at s[a:b] is a whole number, not part of a longer
// number, a word, a decimal or an identifier.
func digitBounded(s string, a, b int) bool {
	if a > 0 {
		c := s[a-1]
		if isAlnumByte(c) || c == '_' || c == '.' || c == '/' || (c == '-' || c == '+') && a > 1 && isAlnumByte(s[a-2]) {
			return false
		}
	}
	if b < len(s) {
		c := s[b]
		if isAlnumByte(c) || c == '_' {
			return false
		}
		if (c == '.' || c == '-' || c == '/') && b+1 < len(s) && isAlnumByte(s[b+1]) {
			return false
		}
	}
	return true
}

// inURLAuthority: s[a] is in the user/host part of a URL (scheme://…@host).
func inURLAuthority(s string, a int) bool {
	start := strings.LastIndexAny(s[:a], " \t\r\n\"'`<>()[]{}")
	seg := s[start+1 : a]
	i := strings.Index(seg, "://")
	return i >= 0 && !strings.ContainsAny(seg[i+3:], "/?#")
}

func sameSeparator(v string) bool {
	var sep byte
	for i := 0; i < len(v); i++ {
		if c := v[i]; c == ' ' || c == '-' {
			if sep != 0 && c != sep {
				return false
			}
			sep = c
		}
	}
	return true
}

func stripSeparators(v string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, v)
}

func countDigits(v string) int {
	n := 0
	for i := 0; i < len(v); i++ {
		if v[i] >= '0' && v[i] <= '9' {
			n++
		}
	}
	return n
}

// hasDigitRun is a cheap precheck: every number these rules find has at
// least three digits in a row, even when written in groups.
func hasDigitRun(s string) bool {
	run := 0
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			if run++; run >= 3 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func atoi(v string) int {
	n := 0
	for i := 0; i < len(v); i++ {
		n = n*10 + int(v[i]-'0')
	}
	return n
}

func isAlnumByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
