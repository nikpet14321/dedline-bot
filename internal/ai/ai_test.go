package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnswer(t *testing.T) {
	status, reply, auth, path := 200, "", "", ""
	var got struct {
		Model     string
		Messages  []Message
		MaxTokens int `json:"max_tokens"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		if status == 307 {
			w.Header().Set("Location", "/other")
		}
		w.WriteHeader(status)
		w.Write([]byte(reply))
	}))
	defer srv.Close()
	ask := func(url, key string) (string, error) {
		return New(url, key, "m1").Answer(context.Background(), []Message{{"user", "привет"}})
	}

	reply = `{"choices":[{"message":{"content":"<think>хм\nхм</think>\n Ответ "}}]}`
	if s, err := ask(srv.URL+"/v1/", "secret"); err != nil || s != "Ответ" || path != "/v1/chat/completions" || auth != "Bearer secret" || got.Model != "m1" || got.Messages[0].Content != "привет" || got.MaxTokens != maxTokens {
		t.Errorf("%q %v %s %s %+v", s, err, path, auth, got)
	}
	if _, err := ask(srv.URL+"/v1/chat/completions", ""); err != nil || path != "/v1/chat/completions" || auth != "" {
		t.Errorf("полный адрес без ключа: %v %s %q", err, path, auth)
	}
	for _, r := range []string{"", "не json", `{}`, `{"choices":[]}`, `{"choices":[{"message":{"content":null}}]}`, `{"choices":[{"message":{"content":"<think>x</think>"}}]}`} {
		reply = r
		if s, err := ask(srv.URL, ""); err == nil {
			t.Errorf("%q → %q без ошибки", r, s)
		}
	}
	for _, code := range []int{307, 401, 500} {
		status, reply = code, `{"error":{"message":"bad key secret"}}`
		if _, err := ask(srv.URL, "secret"); err == nil || strings.Contains(err.Error(), "secret") || path == "/other" {
			t.Errorf("%d: %v %s", code, err, path)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Яндекс просим не сохранять запросы, остальным сервисам лишний заголовок не нужен.
func TestYandexLogging(t *testing.T) {
	for addr, want := range map[string]string{
		"https://ai.api.cloud.yandex.net/v1":          "false",
		"https://api.deepseek.com":                    "",
		"https://ai.api.cloud.yandex.net.example.com": "",
	} {
		c, got := New(addr, "", "m1"), "не отправлен"
		c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			got = r.Header.Get("x-data-logging-enabled")
			return nil, errors.New("без сети")
		})
		c.Answer(context.Background(), nil)
		if got != want {
			t.Errorf("%s: %q", addr, got)
		}
	}
}
