package bot

import (
	"strings"
	"testing"
)

func TestVersionInApp(tt *testing.T) {
	t := newFilesTest(tt)
	built = "24.12.2026 в 23:10"
	tt.Cleanup(func() { built = "" })
	if _, r := t.c.do(11, "GET", "/api/state", ""); r["version"] != version || r["built"] != built {
		t.Errorf("версия: %v, %v", r["version"], r["built"])
	}
}

func TestReleases(tt *testing.T) {
	if releases[0].version != version {
		tt.Fatalf("в releases нет списка изменений версии %s", version)
	}
	for _, r := range releases {
		for _, s := range append(append([]string{}, r.all...), r.owner...) {
			if s == "" || strings.ContainsAny(s, "<>") { // приложение показывает это как простой текст
				tt.Errorf("версия %s: %q", r.version, s)
			}
		}
	}
	t := newFilesTest(tt)
	for id, owner := range map[int64]bool{999: false, 10: false, adminID: true} {
		_, r := t.c.do(id, "GET", "/api/releases", "")
		first := r["list"].([]any)[0].(map[string]any)
		if _, got := first["owner"]; got != owner || first["version"] != version || len(first["items"].([]any)) == 0 {
			t.Errorf("что нового для %d: %v", id, first)
		}
	}
}
