package plugin

import (
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
)

func TestTaskAssetObjectKeyCollectionBranches(t *testing.T) {
	if got := collectTaskAssetObjectKeys(nil); got != nil {
		t.Fatalf("nil task keys = %v, want nil", got)
	}
	task := &ent.Task{
		Attributes: map[string]interface{}{
			taskInputAssetObjectKeysField: []any{"input/a.png", []string{"input/b.png"}, map[string]any{"nested": "input/c.png"}},
		},
		Output: map[string]interface{}{
			taskOutputAssetObjectKeysField: map[string]any{"one": "output/a.png", "empty": ""},
			"nested": []any{
				"see /assets-runtime/tasks%2Fone.png?download=1",
				map[string]any{"html": `<img src="/assets-runtime/tasks/two.png">`},
			},
		},
	}
	keys := collectTaskAssetObjectKeys(task)
	want := []string{"input/a.png", "input/b.png", "input/c.png", "output/a.png", "tasks/one.png", "tasks/two.png"}
	if len(keys) != len(want) {
		t.Fatalf("asset keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("asset keys = %v, want %v", keys, want)
		}
	}
	if key, err := runtimeAssetURLToObjectKey("/assets-runtime/folder/%ZZ"); err == nil || key != "" {
		t.Fatalf("bad runtime asset URL key=%q err=%v, want decode error", key, err)
	}
	if key, err := runtimeAssetURLToObjectKey("/assets-runtime/"); err != nil || key != "" {
		t.Fatalf("empty runtime asset URL key=%q err=%v, want empty nil", key, err)
	}
}
