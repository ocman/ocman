package platforms

import (
	"reflect"
	"testing"
)

func TestLivePromptFields(t *testing.T) {
	prompt := LivePrompt{"id": "per_1", "count": 2, "patterns": []any{"a", 3, "b"}, "always": []string{"c"}, "empty": []any{}}
	if prompt.StringField("id") != "per_1" || prompt.StringField("count") != "" || prompt.StringField("missing") != "" {
		t.Fatal("string field read a non-string value")
	}
	for key, want := range map[string][]string{"patterns": {"a", "b"}, "always": {"c"}, "empty": {}, "id": nil, "missing": nil} {
		if got := prompt.StringsField(key); !reflect.DeepEqual(got, want) {
			t.Fatalf("StringsField(%q) = %#v, want %#v", key, got, want)
		}
	}
}
