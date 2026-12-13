package sdo

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSSO имитирует СДО с входом через Keycloak: /auth/oidc/ → SSO → форма с кодом → СДО.
type fakeSSO struct {
	mu        sync.Mutex
	identity  string // какую cookie KEYCLOAK_IDENTITY SSO считает живой
	rotated   string // какую cookie SSO выдаёт взамен при входе
	codeHost  string // куда SSO предлагает отправить код (по умолчанию — в СДО)
	session   string // живая сессия СДО
	logins    int
	codes     map[string]bool
	states    map[string]bool
	lastQuery url.Values
}

func (f *fakeSSO) server(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/auth/oidc/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodGet {
			state := fmt.Sprintf("st%d", len(f.states))
			f.states[state] = true
			q := url.Values{"client_id": {"moodle"}, "response_mode": {"form_post"}, "state": {state},
				"redirect_uri": {srv.URL + "/auth/oidc/"}}
			http.Redirect(w, r, "/realms/mirea/protocol/openid-connect/auth?"+q.Encode(), http.StatusSeeOther)
			return
		}
		r.ParseForm()
		if !f.codes[r.PostForm.Get("code")] || !f.states[r.PostForm.Get("state")] {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		delete(f.codes, r.PostForm.Get("code"))
		f.logins++
		f.session = fmt.Sprintf("new%d", f.logins)
		http.SetCookie(w, &http.Cookie{Name: "MoodleSession", Value: f.session, Path: "/"})
		http.Redirect(w, r, "/my/", http.StatusSeeOther)
	})
	mux.HandleFunc("/my/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c, err := r.Cookie("MoodleSession")
		if err != nil || c.Value != f.session {
			http.Redirect(w, r, "/login/index.php", http.StatusSeeOther)
			return
		}
		io.WriteString(w, `<script>M.cfg={"sesskey":"K"};</script>`)
	})
	mux.HandleFunc("/login/index.php", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body class="notloggedin">login</body></html>`)
	})
	mux.HandleFunc("/realms/mirea/protocol/openid-connect/auth", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		f.lastQuery = q
		c, err := r.Cookie("KEYCLOAK_IDENTITY")
		if err != nil || c.Value != f.identity {
			if q.Get("prompt") == "none" {
				fmt.Fprintf(w, `<form method="post" action="%s"><input type="hidden" name="error" value="login_required"></form>`, q.Get("redirect_uri"))
				return
			}
			io.WriteString(w, `<form id="kc-form-login"><input name="username"><input name="password" type="password"></form>`)
			return
		}
		if f.rotated != "" {
			f.identity = f.rotated
			http.SetCookie(w, &http.Cookie{Name: "KEYCLOAK_IDENTITY", Value: f.rotated, Path: "/realms/mirea/", HttpOnly: true})
		}
		code := fmt.Sprintf("code%d", len(f.codes)+f.logins)
		f.codes[code] = true
		action := q.Get("redirect_uri")
		if f.codeHost != "" {
			action = "http://" + f.codeHost + "/steal"
		}
		fmt.Fprintf(w, `<html><body onload="document.forms[0].submit()"><form method="post" action="%s">
<input type="hidden" name="code" value="%s"><input type="hidden" name="state" value="%s"><input type="hidden" name="iss" value="x"></form></body></html>`,
			action, code, q.Get("state"))
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newSSOClient(t *testing.T, f *fakeSSO) *Client {
	srv := f.server(t)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetSSOURL(srv.URL + "/realms/mirea"); err != nil {
		t.Fatal(err)
	}
	c.retry = nil
	return c
}

func TestReloginViaSSO(t *testing.T) {
	f := &fakeSSO{identity: "ID1", rotated: "ID2", codes: map[string]bool{}, states: map[string]bool{}}
	c := newSSOClient(t, f)
	ctx := context.Background()

	c.SetSession("old-dead")
	if err := c.Check(ctx); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("старая сессия должна быть мёртвой: %v", err)
	}

	c.SetSSO("KEYCLOAK_IDENTITY=ID1; KEYCLOAK_SESSION=abc")
	if c.SSO() != "ID1" {
		t.Fatalf("SSO = %q", c.SSO())
	}
	if err := c.Relogin(ctx); err != nil {
		t.Fatalf("Relogin: %v", err)
	}
	if c.Session() != "new1" {
		t.Fatalf("новая сессия СДО = %q", c.Session())
	}
	if c.SSO() != "ID2" {
		t.Fatalf("обновлённая cookie SSO не сохранилась: %q", c.SSO())
	}
	if err := c.Check(ctx); err != nil {
		t.Fatalf("после перезахода СДО не пускает: %v", err)
	}

	// Пинг: SSO жива, код запрошен для СДО с prompt=none, сессия СДО не тронута.
	if err := c.SSOPing(ctx); err != nil {
		t.Fatalf("SSOPing: %v", err)
	}
	if f.lastQuery.Get("prompt") != "none" || f.lastQuery.Get("client_id") != "moodle" ||
		f.lastQuery.Get("redirect_uri") != strings.TrimRight(c.base.String(), "/")+"/auth/oidc/" {
		t.Fatalf("параметры пинга: %v", f.lastQuery)
	}
	if f.logins != 1 || c.Session() != "new1" {
		t.Fatalf("пинг не должен заходить в СДО: logins=%d session=%q", f.logins, c.Session())
	}

	// SSO умерла: пинг и перезаход говорят ErrSSOExpired.
	f.mu.Lock()
	f.identity = "другая"
	f.mu.Unlock()
	if err := c.SSOPing(ctx); !errors.Is(err, ErrSSOExpired) {
		t.Fatalf("пинг мёртвой SSO: %v", err)
	}
	if err := c.Relogin(ctx); !errors.Is(err, ErrSSOExpired) {
		t.Fatalf("перезаход с мёртвой SSO: %v", err)
	}
}

func TestSSOCodeOnlyToSDO(t *testing.T) {
	f := &fakeSSO{identity: "ID1", codeHost: "evil.example", codes: map[string]bool{}, states: map[string]bool{}}
	c := newSSOClient(t, f)
	c.SetSSO("ID1")
	err := c.Relogin(context.Background())
	if err == nil || !strings.Contains(err.Error(), "чужой адрес") {
		t.Fatalf("код нельзя отправлять на чужой адрес: %v", err)
	}
}

func TestSSOValueAndExpiry(t *testing.T) {
	if got := ParseSSOValue(` "abc.def.ghi" `); got != "abc.def.ghi" {
		t.Fatal(got)
	}
	if got := ParseSSOValue("AUTH_SESSION_ID=1; KEYCLOAK_IDENTITY=tok.en.x; other=2"); got != "tok.en.x" {
		t.Fatal(got)
	}
	exp := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d,"sub":"u"}`, exp.Unix())))
	if got := SSOExpiry("hdr." + payload + ".sig"); !got.Equal(exp) {
		t.Fatalf("срок: %v", got)
	}
	if !SSOExpiry("не-токен").IsZero() {
		t.Fatal("из мусора срок не читается")
	}
}
