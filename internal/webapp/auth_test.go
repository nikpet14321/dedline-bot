package webapp

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Строки посчитаны отдельно (Python, hmac), чтобы тест не проверял код самим собой.
const (
	testToken     = "123456:TEST"
	withSignature = "auth_date=1797930000&query_id=AAE&signature=c2ln&user=%7B%22id%22%3A111%2C%22first_name%22%3A%22%D0%90%D0%BD%D1%8F%22%2C%22last_name%22%3A%22%22%2C%22username%22%3A%22anya%22%7D&hash=59b099994411abfb14d6fb3d4b2aa66de1d7cfe19448ea83113f26dc81951d99" // signature входит в строку проверки
	noSignature   = "auth_date=1797930000&query_id=AAE&signature=c2ln&user=%7B%22id%22%3A111%2C%22first_name%22%3A%22%D0%90%D0%BD%D1%8F%22%2C%22last_name%22%3A%22%22%2C%22username%22%3A%22anya%22%7D&hash=4a1d8ed8626af82fbe83e8fd1792195000f4d930dfa3c0a401440b6fc0d736e7" // signature не входит
)

var signedAt = time.Unix(1797930000, 0)

func TestValidate(t *testing.T) {
	for _, raw := range []string{withSignature, noSignature} {
		u, err := Validate(raw, testToken, signedAt.Add(time.Hour), 24*time.Hour)
		if err != nil || u.ID != 111 || u.FirstName != "Аня" || u.UserName != "anya" {
			t.Fatalf("верная подпись: %+v %v", u, err)
		}
	}
	bad := map[string]string{
		"пусто":            "",
		"чужой id":         strings.Replace(withSignature, "111", "222", 1),
		"новая дата":       strings.Replace(withSignature, "1797930000", "1797930001", 1),
		"лишнее поле":      withSignature + "&x=1",
		"повтор поля":      withSignature + "&user=%7B%22id%22%3A222%7D",
		"без подписи":      withSignature[:strings.Index(withSignature, "&hash=")],
		"короткая подпись": withSignature[:len(withSignature)-2],
	}
	for name, raw := range bad {
		if _, err := Validate(raw, testToken, signedAt, 24*time.Hour); err != ErrBadInitData {
			t.Errorf("%s: ожидался отказ, получено %v", name, err)
		}
	}
	if _, err := Validate(withSignature, "другой:токен", signedAt, 24*time.Hour); err != ErrBadInitData {
		t.Errorf("чужой токен: %v", err)
	}
	if _, err := Validate(withSignature, testToken, signedAt.Add(25*time.Hour), 24*time.Hour); err != ErrExpired {
		t.Errorf("старые данные: %v", err)
	}
	if _, err := Validate(withSignature, testToken, signedAt.Add(-time.Hour), 24*time.Hour); err != ErrBadInitData {
		t.Errorf("данные из будущего: %v", err)
	}
}

func TestStatic(t *testing.T) {
	h := Static()
	get := func(path, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := get("/", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "{{version}}") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors https://web.telegram.org") {
		t.Fatalf("страница: %d %v", w.Code, w.Header())
	}
	if get("/", w.Header().Get("ETag")).Code != 304 {
		t.Error("неизменившаяся страница должна отдаваться как 304")
	}
	for path, code := range map[string]int{"/app.js": 200, "/app.css": 200, "/.env": 404, "/state.json": 404, "/static/app.js": 404} {
		if got := get(path, "").Code; got != code {
			t.Errorf("%s: %d, ожидалось %d", path, got, code)
		}
	}
}
