package bot

import "testing"

func TestVersionInApp(tt *testing.T) {
	t := newFilesTest(tt)
	built = "24.12.2026 в 23:10"
	tt.Cleanup(func() { built = "" })
	if _, r := t.c.do(11, "GET", "/api/state", ""); r["version"] != version || r["built"] != built {
		t.Errorf("версия: %v, %v", r["version"], r["built"])
	}
}
