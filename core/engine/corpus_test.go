package engine

// Detection corpus: each case lists values that must be masked and values that
// must survive as written. Several cases are adapted from Magpie's
// internal/redact eval set (Copyright (c) 2026 yetone, MIT License). All keys
// are made up, in the vendors' shapes.

import (
	"strings"
	"testing"
)

const (
	tOpenAI = "sk-proj-" + "Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0"
	tGitHub = "ghp_" + "0123456789abcdefghijABCDEFGHIJ0123"
	tGoogle = "AIzaSy" + "B3xQ9mLk2Vr7TpW4nZs8YhC1dFgJ6uKe0oA"
	tJWT    = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." + "eyJzdWIiOiI0MjEiLCJuYW1lIjoiTWFyaWEifQ." + "x7Hq2LmZ9pVb4WnT8sRc1YeKd6gJ3uFa0oNi5vQwE"
	tStripe = "sk_live_" + "51Hx9aBcDeFgHiJkLmNoPqRsT"
	tAnthro = "sk-ant-api03-" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	tAWSID  = "AKIA" + "IOSFODNN7EXAMPLE"
	tAWSSec = "wJalrXUtnFEMI/K7MDENG/" + "bPxRfiCYEXAMPLEKEY"
	tSlack  = "xoxb-" + "123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx"
)

type corpusCase struct {
	name string
	text string
	mask []string
	keep []string
}

var corpus = []corpusCase{
	{name: "dotenv", text: `# app settings
DATABASE_URL=postgres://app:hunter2pass@db.acme-corp.cn:5432/orders
OPENAI_API_KEY=` + tOpenAI + `
STRIPE_SECRET_KEY=` + tStripe + `
REDIS_PASSWORD="p@ss w0rd;$x"
export JWT_SECRET=s3cr3t-Value-2024
AWS_ACCESS_KEY_ID=` + tAWSID + `
AWS_SECRET_ACCESS_KEY=` + tAWSSec + `
PORT=8080
DEBUG=true
SORT_KEY=created_at
PRIVATE_KEY_PATH=~/.ssh/id_ed25519
`,
		mask: []string{"hunter2pass", tOpenAI, tStripe, "p@ss w0rd;$x", "s3cr3t-Value-2024", tAWSID, tAWSSec},
		keep: []string{"PORT=8080", "DEBUG=true", "SORT_KEY=created_at", "db.acme-corp.cn:5432/orders", "postgres://app:", "~/.ssh/id_ed25519", "# app settings"}},

	{name: "yaml-k8s", text: `spring:
  datasource:
    url: jdbc:mysql://localhost:3306/app
    username: root
    password: Sup3rS3cret!
env:
  - name: DB_PASSWORD
    value: "k8s-Pa55word"
  - name: LOG_LEVEL
    value: info
  - name: API_TOKEN
    valueFrom:
      secretKeyRef:
        name: db-secret
        key: password
`,
		mask: []string{"Sup3rS3cret!", "k8s-Pa55word"},
		keep: []string{"username: root", "value: info", "name: db-secret", "key: password", "jdbc:mysql://localhost:3306/app"}},

	{name: "json", text: `{"github_token": "` + tGitHub + `", "apiKey": "` + tGoogle + `", "max_tokens": 4096, "token_type": "Bearer",
 "password": "${DB_PASS}", "access_token_expires_at": "2026-08-30T11:44:31.312645+08:00", "client_secret": "cs_8f7e6d5c4b3a2918", "js-tokens": "^4.0.0"}`,
		mask: []string{tGitHub, tGoogle, "cs_8f7e6d5c4b3a2918"},
		keep: []string{`"max_tokens": 4096`, `"token_type": "Bearer"`, "${DB_PASS}", "2026-08-30T11:44:31.312645+08:00", `"js-tokens": "^4.0.0"`}},

	{name: "escaped-json", text: `{"body":"{\"password\":\"Esc4ped-Pw\",\"user\":\"bob\"}"}`,
		mask: []string{"Esc4ped-Pw"}, keep: []string{`\"user\":\"bob\"`}},

	{name: "python", text: `client = OpenAI(api_key="` + tAnthro + `")
password = os.environ["DB_PASSWORD"]
token = get_token()
db_password: str = "Tr0ub4dor&3"
secret_key = settings.SECRET_KEY
`,
		mask: []string{tAnthro, "Tr0ub4dor&3"},
		keep: []string{`os.environ["DB_PASSWORD"]`, "get_token()", "settings.SECRET_KEY"}},

	{name: "javascript", text: `const config = { apiKey: process.env.API_KEY, secret: "abc123XYZ789", sortKey: "name" };
interface User { password: string; token?: string }
`,
		mask: []string{"abc123XYZ789"},
		keep: []string{"process.env.API_KEY", `sortKey: "name"`, "password: string"}},

	{name: "go", text: `cfg := Config{
	Password: "hunter2-Go-99",
	APIKey:   os.Getenv("API_KEY"),
	Timeout:  30 * time.Second,
}`,
		mask: []string{"hunter2-Go-99"}, keep: []string{`os.Getenv("API_KEY")`, "30 * time.Second"}},

	{name: "curl", text: `curl -H "Authorization: Bearer abcDEF123456ghiJKL789mno" -H "X-Api-Key: 9f8e7d6c5b4a39281706f5e4" -u admin:Adm1nPass! https://api.example.com/v1/items`,
		mask: []string{"abcDEF123456ghiJKL789mno", "9f8e7d6c5b4a39281706f5e4", "Adm1nPass!"},
		keep: []string{"-u admin:", "https://api.example.com/v1/items", "Authorization: Bearer "}},

	{name: "http-headers", text: "GET /v1/me HTTP/1.1\nHost: api.example.com\nAuthorization: Basic YWxhZGRpbjpvcGVuc2VzYW1l\nCookie: session=8f7e6d5c4b3a; theme=dark\n",
		mask: []string{"YWxhZGRpbjpvcGVuc2VzYW1l", "session=8f7e6d5c4b3a; theme=dark"},
		keep: []string{"Host: api.example.com", "GET /v1/me HTTP/1.1"}},

	{name: "logs", text: `2026-11-28 14:02:11 ERROR auth failed for user=alice password=Wint3r!2026 from 10.0.0.12
2026-11-28 14:02:12 INFO retry with token=` + tJWT + `
2026-11-28 14:02:13 WARN credentials Wint3r!2026 rejected again (attempt 3)
`,
		mask: []string{"Wint3r!2026", tJWT},
		keep: []string{"user=alice", "10.0.0.12", "2026-11-28 14:02:13 WARN credentials ", "(attempt 3)"}},

	{name: "cjk", text: "数据库密码：Abc12345，测试环境的 token 是 tk9f8e7d6c5b4a，密钥为 2048 位。密码是什么？",
		mask: []string{"Abc12345", "tk9f8e7d6c5b4a"}, keep: []string{"2048 位", "密码是什么"}},

	{name: "pem", text: "key: |\n  -----BEGIN OPENSSH PRIVATE KEY-----\n  b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW\n  QyNTUxOQAAACDx2u4bXv9kz7Yq1fV3dE0Hn5mJt8sLw6rQpZ2aB4cU0wAAAJhR\n  -----END OPENSSH PRIVATE KEY-----\nuser: deploy\n",
		mask: []string{"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW", "BEGIN OPENSSH PRIVATE KEY"},
		keep: []string{"user: deploy", "key: |"}},

	{name: "xml-and-toml", text: `<config><password>Xml-Secr3t</password><host>db</host></config>
<add key="ApiKey" value="abcd1234efgh5678"/>
[database]
password = "toml-P4ss"
spring.datasource.password=Pr0p-pass
`,
		mask: []string{"Xml-Secr3t", "abcd1234efgh5678", "toml-P4ss", "Pr0p-pass"}, keep: []string{"<host>db</host>", "[database]"}},

	{name: "connection-string", text: `Server=tcp:x.database.windows.net;Database=app;User ID=sa;Password=MyS3cr3t#;Encrypt=True`,
		mask: []string{"MyS3cr3t#"}, keep: []string{"User ID=sa;", ";Encrypt=True", "Database=app;"}},

	{name: "vendor-tokens", text: "slack: " + tSlack + "\nmysql -uroot -pMyDbPass42 app\nsshpass -p 'SshP4ss!' ssh deploy@host",
		mask: []string{tSlack, "MyDbPass42", "SshP4ss!"}, keep: []string{"mysql -uroot -p", "ssh deploy@host"}},

	{name: "pii-python", text: `# 附带个人敏感信息
info = {
    "mobile": "13800138000",
    "idcard": "310101199001011234",
    "bank_card": "6222021202012345678",
}
SSH_KEY = "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQDfakecontent user@test"
DATABASE_URL = "postgresql://user:Pa55@Pass99@127.0.0.1:5432/testdb"
`,
		mask: []string{"13800138000", "310101199001011234", "6222021202012345678", "Pass99"},
		keep: []string{`"mobile": "`, `"idcard": "`, `"bank_card": "`, "user@test", "postgresql://user:", "@127.0.0.1:5432/testdb"}},

	{name: "pii-english", text: `Customer: John Doe <john.doe@acme-mail.io>
Phone: +1 (415) 555-0132, alt 415.555.0199
SSN: 123-45-6789
Card on file: 4111 1111 1111 1111 (exp 12/27)
passport_no=X12345678
user.phoneNumber = "020 7946 0958"
iban: GB82WEST12345698765432
`,
		mask: []string{"john.doe@acme-mail.io", "(415) 555-0132", "415.555.0199", "123-45-6789", "4111 1111 1111 1111", "X12345678", "020 7946 0958", "GB82WEST12345698765432"},
		keep: []string{"Customer: John Doe <", "(exp 12/27)", "passport_no=", "iban: "}},

	{name: "pii-chinese", text: `客户张三，手机 +86 139-1234-5678，联系电话：021-62345678
身份证号：11010519491231002X，邮箱 zhangsan@qq.com
银行卡号是 6228480402564890018。证件号码为 E12345678。
`,
		mask: []string{"139-1234-5678", "021-62345678", "11010519491231002X", "zhangsan@qq.com", "6228480402564890018", "E12345678"},
		keep: []string{"客户张三", "联系电话：", "身份证号：", "银行卡号是 ", "证件号码为 "}},

	{name: "not-pii", text: `created_at=1732867200000 snowflake=1866342178412347392 order_no=20241129000123
listen 192.168.100.12:8080, released 2024-11-29, build 2019-2024
git clone git@github.com:org/repo.git && ssh deploy@build-01
npm i react@18.3.1 @types/node
user_id: 10086
price: 13800138000.50
id: 3f2b6c1e-8a4d-4f7e-9b1a-2c3d4e5f6a7b
card_title: "Weekly report"
tel_prefix: +86
`,
		keep: []string{"1732867200000", "1866342178412347392", "20241129000123", "192.168.100.12:8080", "2024-11-29", "2019-2024",
			"git@github.com:org/repo.git", "deploy@build-01", "react@18.3.1", "user_id: 10086", "13800138000.50", "Weekly report", "+86"}},

	{name: "not-secrets", text: `sha256: 80efc1803eda7c095a79741d2008c07e2e0a57b01bac8825fbeb448fd097998c
commit b855cfee9a1c3d4e5f60718293a4b5c6d7e8f901
session 3f2b6c1e-8a4d-4f7e-9b1a-2c3d4e5f6a7b
rg -n 'password|passwd|secret_key|api_token' --glob '*.go'
max_tokens=4096
password: ********
api_key: <YOUR_API_KEY>
token: your_token_here
token_url: https://oauth.example.com/token
password_min_length: 12
The password must be at least 12 characters long.
magpie v0.1.1513 built with go1.26.8
"tool_use_id":"toolu_01XkP9qLm2VbT7wZ4nR8sYc3"
git clone https://git@gitlab.acme-corp.cn/team/repo.git
`,
		keep: []string{"80efc1803eda7c095a79741d2008c07e2e0a57b01bac8825fbeb448fd097998c", "b855cfee9a1c3d4e5f60718293a4b5c6d7e8f901",
			"3f2b6c1e-8a4d-4f7e-9b1a-2c3d4e5f6a7b", "password|passwd|secret_key|api_token", "max_tokens=4096", "********",
			"<YOUR_API_KEY>", "your_token_here", "https://oauth.example.com/token", "password_min_length: 12",
			"The password must be at least 12 characters long.", "v0.1.1513", "toolu_01XkP9qLm2VbT7wZ4nR8sYc3", "git@gitlab.acme-corp.cn"}},
}

func TestCorpus(t *testing.T) {
	for _, c := range corpus {
		t.Run(c.name, func(t *testing.T) {
			m := newMem()
			a, err := Analyze(c.text, Options{}, m)
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			for _, v := range c.mask {
				if strings.Contains(a.Output, v) {
					t.Errorf("not masked: %q\noutput:\n%s", v, a.Output)
				}
			}
			for _, v := range c.keep {
				if !strings.Contains(a.Output, v) {
					t.Errorf("should be kept as written: %q\noutput:\n%s", v, a.Output)
				}
			}
			// restoring the masked text gives back the input exactly
			m.commit(a)
			if got := Restore(a.Output, m).Output; got != c.text {
				t.Errorf("round trip failed:\n got: %q\nwant: %q", got, c.text)
			}
			if len(c.mask) == 0 && len(a.Selected()) > 0 {
				for _, it := range a.Selected() {
					t.Errorf("false positive: %q (%s, rule %s, field %q)", it.Value, it.Kind, it.Rule, it.Field)
				}
			}
		})
	}
}
