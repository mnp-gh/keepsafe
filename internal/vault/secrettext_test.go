package vault

import (
	"encoding/json"
	"testing"
)

func TestSecretTextDecodesLikeAString(t *testing.T) {
	for _, value := range []string{"", "plain words", `q"uote\back/slash`, "tab\tnew\nline", "é 👨‍👩‍👧  ", "\x01"} {
		encoded, _ := json.Marshal(value)
		var text secretText
		if err := json.Unmarshal(encoded, &text); err != nil || string(text) != value {
			t.Errorf("%s: %q, %v", encoded, text, err)
		}
	}
	var text secretText
	if err := json.Unmarshal([]byte(`"😀 \ud83d"`), &text); err != nil || string(text) != "😀 �" {
		t.Errorf("surrogates: %q, %v", text, err)
	}
	if err := json.Unmarshal([]byte(`12`), &text); err == nil {
		t.Error("a number taken as a secret")
	}
}
