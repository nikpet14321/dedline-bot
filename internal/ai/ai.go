// Package ai — маленький клиент к любому сервису с API в формате OpenAI (/chat/completions).
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	timeout  = 45 * time.Second
	maxReply = 1 << 20
	// Больше столько модель писать не должна: каждый токен стоит денег. Запас нужен моделям, которые сначала рассуждают.
	maxTokens = 4000
)

// Message — реплика: Role — system, user или assistant.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Client struct {
	url, key, model string
	http            *http.Client
}

// New собирает клиента. addr — адрес API (https://…/v1), key можно не задавать для модели на своём сервере.
func New(addr, key, model string) *Client {
	addr = strings.TrimRight(addr, "/")
	if !strings.HasSuffix(addr, "/chat/completions") {
		addr += "/chat/completions"
	}
	return &Client{url: addr, key: key, model: model, http: &http.Client{
		Timeout: timeout,
		// Ключ и текст вопроса уходят только на адрес из настроек.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Рассуждения некоторые модели присылают прямо в ответе.
var thinkRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

func isYandex(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".yandex.net") || strings.HasSuffix(host, ".yandex.cloud")
}

// Answer отправляет переписку и возвращает ответ модели.
func (c *Client) Answer(ctx context.Context, msgs []Message) (string, error) {
	body, err := json.Marshal(map[string]any{"model": c.model, "messages": msgs, "max_tokens": maxTokens})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if isYandex(req.URL) {
		req.Header.Set("x-data-logging-enabled", "false") // иначе Яндекс сохраняет запросы у себя
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		// Текст ошибки не пишем: сервис может повторить в нём ключ или сам вопрос.
		return "", fmt.Errorf("ИИ: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", errors.New("ИИ: непонятный ответ")
	}
	if len(out.Choices) == 0 {
		return "", errors.New("ИИ: пустой ответ")
	}
	text := strings.TrimSpace(thinkRe.ReplaceAllString(out.Choices[0].Message.Content, ""))
	if text == "" {
		return "", errors.New("ИИ: пустой ответ")
	}
	return text, nil
}
