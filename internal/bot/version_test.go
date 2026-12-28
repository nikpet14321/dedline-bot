package bot

import (
	"os"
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
		list, got := r["list"].([]any), false
		for _, x := range list { // не в каждой версии есть что-то только для владельца
			if _, ok := x.(map[string]any)["owner"]; ok {
				got = true
			}
		}
		first := list[0].(map[string]any)
		if got != owner || first["version"] != version || len(first["items"].([]any)) == 0 {
			t.Errorf("что нового для %d: %v", id, first)
		}
	}
}

// Историю изменений на GitHub легко забыть: приложение её не показывает.
func TestChangelog(t *testing.T) {
	data, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(data), "\n## ")
	if !strings.HasPrefix(list, version+" — ") {
		t.Errorf("в CHANGELOG.md первой должна идти версия %s", version)
	}
	for _, r := range releases {
		if !strings.Contains(string(data), "\n## "+r.version+" — ") {
			t.Errorf("в CHANGELOG.md нет версии %s", r.version)
		}
	}
}
