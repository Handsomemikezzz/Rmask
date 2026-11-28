package detect

import (
	"reflect"
	"testing"
)

func TestSplitWords(t *testing.T) {
	for in, want := range map[string][]string{
		"DB_PASSWORD": {"db", "password"}, "apiKey": {"api", "key"}, "APIKey": {"api", "key"},
		"x-api-key": {"x", "api", "key"}, "spring.datasource.password": {"spring", "datasource", "password"},
		"clientSecret2": {"client", "secret2"},
	} {
		if got := splitWords(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitWords(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestClassifyName(t *testing.T) {
	secret := map[string]string{
		"password": KindPassword, "DB_PASS": KindPassword, "mysqlPassword": KindPassword, "passwd": KindPassword,
		"GITHUB_TOKEN": KindToken, "accessToken": KindToken, "refresh_token": KindToken, "sessionId": KindToken,
		"OPENAI_API_KEY": KindAPIKey, "apiKey": KindAPIKey, "x-api-key": KindAPIKey, "STRIPE_KEY": KindSecret,
		"client_secret": KindSecret, "aws_secret_access_key": KindSecret, "signingKey": KindSecret,
		"Authorization": KindToken, "Cookie": KindSecret, "credentials": KindSecret,
	}
	for n, want := range secret {
		c, ok := classifyName(n)
		if !ok || c.kind != want {
			t.Errorf("classifyName(%q) = %v %v, want %s", n, c, ok, want)
		}
	}
	for _, n := range []string{"max_tokens", "token_type", "password_min_length", "secretName", "secretKeyRef", "sort_key",
		"SORT_KEY", "PUBLIC_KEY", "cacheKey", "page_token", "eos_token", "token_url", "access_token_expires_at",
		"api_key_id", "tokenizer", "keyboard", "primaryKey", "password_hash_algorithm", "monkey"} {
		if c, ok := classifyName(n); ok {
			t.Errorf("classifyName(%q) = %v, want not a secret", n, c)
		}
	}
}
