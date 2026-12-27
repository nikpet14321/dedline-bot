package sdo

// Автоперезаход через SSO МИРЭА (Keycloak, sso.mirea.ru/realms/mirea).
//
// Как входит браузер: СДО (/auth/oidc/) отправляет на sso.mirea.ru, там логин, пароль и 2FA,
// после чего SSO присылает в СДО форму с одноразовым кодом и СДО создаёт сессию.
// Если у SSO уже есть живая сессия (cookie KEYCLOAK_IDENTITY), пароль и 2FA не спрашиваются —
// SSO сразу отдаёт форму с кодом. Этим бот и пользуется, когда сессия СДО истекает.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	ssoCookieName = "KEYCLOAK_IDENTITY"
	ssoClientID   = "moodle"
	// DefaultSSOURL — realm Keycloak, через который входит СДО МИРЭА.
	DefaultSSOURL = "https://sso.mirea.ru/realms/mirea"
)

// ErrSSOExpired — сессия SSO недействительна: войти сам бот уже не сможет, нужна новая cookie /sso.
var ErrSSOExpired = errors.New("сессия SSO истекла или недействительна")

// SetSSOURL задаёт адрес realm SSO, например https://sso.mirea.ru/realms/mirea.
func (c *Client) SetSSOURL(raw string) error {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/") + "/")
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("адрес SSO должен быть вида %s, получено %q", DefaultSSOURL, raw)
	}
	c.mu.Lock()
	c.ssoBase = u
	c.mu.Unlock()
	return nil
}

// Browser — клиент с теми же cookie: по сессии SSO бот входит и в другие сервисы МИРЭА.
func (c *Client) Browser() *http.Client {
	return &http.Client{Jar: c.jar, Transport: c.http.Transport}
}

func (c *Client) sso() *url.URL {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ssoBase
}

var identityRe = regexp.MustCompile(ssoCookieName + `=([^;\s]+)`)

// ParseSSOValue достаёт значение KEYCLOAK_IDENTITY из присланного текста:
// голое значение, «KEYCLOAK_IDENTITY=…» или целая строка cookie.
func ParseSSOValue(s string) string {
	if m := identityRe.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return strings.Trim(strings.TrimSpace(s), `"' ;`)
}

// SetSSO задаёт cookie SSO (пустое значение — удалить).
func (c *Client) SetSSO(value string) {
	base := c.sso()
	value = ParseSSOValue(value)
	ck := &http.Cookie{Name: ssoCookieName, Value: value, Path: base.Path, Secure: base.Scheme == "https"}
	if value == "" {
		ck.MaxAge = -1
	}
	c.jar.SetCookies(base, []*http.Cookie{ck})
}

// SSO возвращает текущее значение cookie SSO (SSO может выдать новое при входе).
func (c *Client) SSO() string {
	for _, ck := range c.jar.Cookies(c.sso()) {
		if ck.Name == ssoCookieName {
			return ck.Value
		}
	}
	return ""
}

// SSOExpiry — до какого момента действует сессия SSO (поле exp внутри cookie-токена).
// Подпись не проверяется: это только подсказка для напоминания. Если срок не прочитать — нулевое время.
func SSOExpiry(value string) time.Time {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}
	}
	var p struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Exp <= 0 {
		return time.Time{}
	}
	return time.Unix(p.Exp, 0)
}

// Relogin входит в СДО заново через сессию SSO — без пароля и 2FA.
// При успехе у клиента новая cookie MoodleSession (её надо сохранить).
func (c *Client) Relogin(ctx context.Context) error {
	if c.SSO() == "" {
		return ErrSSOExpired
	}
	// старая сессия СДО больше не нужна — входим с чистого листа
	c.jar.SetCookies(c.base, []*http.Cookie{{Name: cookieName, Value: "", Path: "/", MaxAge: -1}})
	c.mu.Lock()
	c.sesskey = ""
	c.mu.Unlock()

	// 1. СДО отправляет на SSO, SSO по cookie сразу отвечает формой с кодом
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.abs("/auth/oidc/?source=loginpage"), nil)
	if err != nil {
		return err
	}
	resp, body, err := c.do(req)
	if err != nil {
		return err
	}
	action, values, err := c.ssoAnswer(resp, body)
	if err != nil {
		return err
	}

	// 2. отдаём код в СДО — так делает браузер, отправляя форму
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, action, strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, _, err := c.do(req); err != nil {
		return err
	}

	// 3. проверяем, что СДО нас пустила
	if err := c.Check(ctx); err != nil {
		if errors.Is(err, ErrSessionExpired) {
			return errors.New("SSO выдала код, но СДО не создала сессию")
		}
		return err
	}
	return nil
}

// SSOPing проверяет, жива ли сессия SSO, не трогая сессию СДО:
// запрашивает у SSO код для СДО с prompt=none (без страницы входа) и сам код не использует.
func (c *Client) SSOPing(ctx context.Context) error {
	if c.SSO() == "" {
		return ErrSSOExpired
	}
	q := url.Values{
		"client_id":     {ssoClientID},
		"response_type": {"code"},
		"scope":         {"openid"},
		"response_mode": {"form_post"},
		"prompt":        {"none"},
		"redirect_uri":  {c.abs("/auth/oidc/")},
		"state":         {randHex()},
		"nonce":         {randHex()},
	}
	u := c.sso().String() + "protocol/openid-connect/auth?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, body, err := c.do(req)
	if err != nil {
		return err
	}
	_, _, err = c.ssoAnswer(resp, body)
	return err
}

// ssoAnswer разбирает страницу, которой ответила SSO. Если это форма с кодом для СДО —
// возвращает её адрес и поля. Страница входа или ошибка login_required — ErrSSOExpired.
func (c *Client) ssoAnswer(resp *http.Response, body []byte) (string, url.Values, error) {
	host := resp.Request.URL.Host
	if host != c.sso().Host {
		return "", nil, fmt.Errorf("вход через SSO: вместо SSO открылась страница %s%s", host, resp.Request.URL.Path)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	if doc.Find(`input[name="error"]`).Length() > 0 {
		return "", nil, ErrSSOExpired // login_required и т.п.
	}
	form := doc.Find("form").FilterFunction(func(_ int, f *goquery.Selection) bool {
		return f.Find(`input[name="code"]`).Length() > 0
	}).First()
	if form.Length() == 0 {
		if doc.Find(`#kc-form-login, input[name="password"], input[name="username"], input[name="otp"], input[name="totp"]`).Length() > 0 {
			return "", nil, ErrSSOExpired // SSO просит войти заново
		}
		return "", nil, fmt.Errorf("SSO вернула непонятную страницу (%s, HTTP %d)", resp.Request.URL.Path, resp.StatusCode)
	}
	actionAttr, _ := form.Attr("action")
	action, err := resp.Request.URL.Parse(actionAttr)
	if err != nil {
		return "", nil, err
	}
	// Код отдаём только в нашу СДО и никуда больше.
	if action.Host != c.base.Host {
		return "", nil, fmt.Errorf("SSO предлагает отправить код на чужой адрес %s", action.Host)
	}
	values := url.Values{}
	form.Find("input[name]").Each(func(_ int, in *goquery.Selection) {
		name, _ := in.Attr("name")
		val, _ := in.Attr("value")
		values.Add(name, val)
	})
	return action.String(), values, nil
}

func randHex() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
