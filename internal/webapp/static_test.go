package webapp

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// Файл с текущей версией в адресе браузер может не перепроверять, а страницу и старые версии — должен.
func TestStaticCache(t *testing.T) {
	h := Static()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		return w
	}
	index := get("/")
	js := regexp.MustCompile(`app\.js\?v=[0-9a-f]+`).FindString(index.Body.String())
	if js == "" {
		t.Fatal("в странице нет версии app.js")
	}
	if c := get("/" + js).Header().Get("Cache-Control"); !strings.Contains(c, "immutable") {
		t.Errorf("текущая версия: %q", c)
	}
	for _, p := range []string{"/", "/app.js", "/app.js?v=old", "/app.css?v="} {
		if c := get(p).Header().Get("Cache-Control"); c != "no-cache" {
			t.Errorf("%s: %q", p, c)
		}
	}
}
