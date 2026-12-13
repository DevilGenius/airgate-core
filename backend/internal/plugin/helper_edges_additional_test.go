package plugin

import (
	"testing"
)

func TestUsageMetadataEdgeBranches(t *testing.T) {
	t.Parallel()

	meta := map[string]string{
		"bad":   "not-a-number",
		"blank": " ",
		"float": "12.7",
	}
	if got := metadataInt(meta, "bad", "blank", "float"); got != 12 {
		t.Fatalf("metadataInt fallback = %d, want 12", got)
	}
	if got := metadataInt(meta, "bad"); got != 0 {
		t.Fatalf("metadataInt invalid = %d, want 0", got)
	}

	out := map[string]string{}
	putMetadataFloat(out, "zero", 0)
	putMetadataFloat(out, "negative", -1)
	putMetadataFloat(out, "positive", 1.25)
	if _, ok := out["zero"]; ok {
		t.Fatal("zero metadata float should be omitted")
	}
	if _, ok := out["negative"]; ok {
		t.Fatal("negative metadata float should be omitted")
	}
	if got := out["positive"]; got != "1.25" {
		t.Fatalf("positive metadata float = %q, want 1.25", got)
	}
}

func TestTaskAssetObjectKeyCollectionEdges(t *testing.T) {
	t.Parallel()

	seen := map[string]struct{}{}
	addStringValues(seen, "missing", nil)
	addStringValues(seen, "missing", map[string]interface{}{"other": "ignored"})
	addStringValues(seen, "assets", map[string]interface{}{
		"assets": map[string]any{
			"nested": []any{"generated/a.png", "", []string{"generated/b.png"}},
		},
	})
	if _, ok := seen["generated/a.png"]; !ok {
		t.Fatal("nested string asset key was not collected")
	}
	if _, ok := seen["generated/b.png"]; !ok {
		t.Fatal("nested []string asset key was not collected")
	}

	collectRuntimeAssetObjectKeys(seen, map[string]any{
		"text": "see /assets-runtime/images/a%2Fb.png?download=1 and /assets-runtime/%zz",
		"list": []string{"/assets-runtime/tasks/c.png"},
	})
	if _, ok := seen["images/a/b.png"]; !ok {
		t.Fatal("escaped runtime asset key was not collected")
	}
	if _, ok := seen["tasks/c.png"]; !ok {
		t.Fatal("runtime asset key from []string was not collected")
	}
	if _, ok := seen["%zz"]; ok {
		t.Fatal("invalid escaped runtime asset URL should be ignored")
	}
}
