package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnswer(t *testing.T) {
	status, reply, auth, path := 200, "", "", ""
	var got struct {
		Model    string
		Messages []Message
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
	if s, err := ask(srv.URL+"/v1/", "secret"); err != nil || s != "Ответ" || path != "/v1/chat/completions" || auth != "Bearer secret" || got.Model != "m1" || got.Messages[0].Content != "привет" {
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
