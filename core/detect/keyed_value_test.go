package detect

import (
	"encoding/json"
	"testing"
)

func TestKeyedValueMatchesFieldDetection(t *testing.T) {
	for _, tc := range []struct {
		name, value string
	}{
		{"db_password", "Wint3r!2026"},
		{"apiKey", "Synthetic7x90"},
		{"client_secret", "cs_8f7e6d5c4b3a2918"},
		{"sort_key", "Fixture123456"},
		{"public_key", "Fixture123456"},
		{"max_tokens", "Fixture123456"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, err := json.Marshal(map[string]string{tc.name: tc.value})
			if err != nil {
				t.Fatal(err)
			}
			source := fieldFindings(string(text))
			logical, ok := KeyedValue(tc.name, tc.value)
			if !ok && len(source) == 0 {
				return
			}
			if !ok || len(source) != 1 || logical.Kind != source[0].Kind || logical.Confidence != source[0].Confidence ||
				logical.Start != 0 || logical.End != len(tc.value) || logical.Field != tc.name ||
				logical.Rule != source[0].Rule {
				t.Fatalf("keyed finding %+v (%t) differs from source findings %+v", logical, ok, source)
			}
		})
	}
}

func TestKeyedValueKeepsDecodedCharacters(t *testing.T) {
	for _, value := range []string{"alpha\"7omega", "alpha\\7omega", "alpha\n7omega", "élève7密碼", "Fïct\\line\"7\n密"} {
		f, ok := KeyedValue("password", value)
		if !ok || f.Kind != KindPassword || f.Confidence != High || f.Start != 0 || f.End != len(value) {
			t.Fatalf("expected the full decoded value to be rated: %+v (%t)", f, ok)
		}
	}
	for _, value := range []string{"", "true", "false", "null", "RMASK_PASSWORD_12ab34cd", "${PASSWORD}", "https://example.com"} {
		if _, ok := KeyedValue("password", value); ok {
			t.Fatal("unexpected credential finding for an excluded value")
		}
	}
	for _, name := range []string{"sort_key", "public_key", "max_tokens"} {
		if _, ok := KeyedValue(name, "Synthetic7x90"); ok {
			t.Fatalf("unexpected credential finding for %s", name)
		}
	}
}
