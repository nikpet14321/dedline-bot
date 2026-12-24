package webapp

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"time"
)

//go:embed static/index.html static/app.css static/app.js
var files embed.FS

// Скрипт Telegram грузится с telegram.org, всё остальное — только с нашего адреса.
// Встраивать страницу в свои окна может только веб-версия Telegram.
const csp = "default-src 'none'; script-src 'self' https://telegram.org; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; connect-src 'self'; base-uri 'none'; form-action 'none'; " +
	"frame-ancestors https://web.telegram.org"

// Static отдаёт интерфейс приложения.
func Static() http.Handler {
	read := func(name string) []byte {
		data, err := files.ReadFile("static/" + name)
		if err != nil {
			panic(err) // файлы вшиты при сборке
		}
		return data
	}
	index, css, js := read("index.html"), read("app.css"), read("app.js")
	sum := sha256.Sum256(append(append(append([]byte{}, index...), css...), js...))
	version := hex.EncodeToString(sum[:6])
	index = bytes.ReplaceAll(index, []byte("{{version}}"), []byte(version))

	serve := func(w http.ResponseWriter, r *http.Request, data []byte, ctype, cache string) {
		h := w.Header()
		h.Set("Content-Type", ctype)
		h.Set("Cache-Control", cache)
		h.Set("ETag", `"`+version+`"`)
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Адрес с текущей версией меняется при каждом обновлении, поэтому такой файл можно не перепроверять.
		cache := "no-cache"
		if r.URL.Query().Get("v") == version {
			cache = "public, max-age=31536000, immutable"
		}
		switch r.URL.Path {
		case "/":
			serve(w, r, index, "text/html; charset=utf-8", "no-cache")
		case "/app.css":
			serve(w, r, css, "text/css; charset=utf-8", cache)
		case "/app.js":
			serve(w, r, js, "text/javascript; charset=utf-8", cache)
		default:
			http.NotFound(w, r)
		}
	})
}
