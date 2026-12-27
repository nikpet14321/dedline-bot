package pulse

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakePulse — Пульс и SSO на разных адресах, как в жизни.
type fakePulse struct {
	pulse, sso *httptest.Server
	alive      bool   // SSO помнит вход
	session    string // живая сессия Пульса
	action     string // куда SSO предлагает отправить код; пусто — в Пульс
	redirect   string // куда вместо SSO отправляет вход
	logins     int
	posts      []string // кому достался код
	answers    map[string][]byte
	status     map[string]string
	blocked    bool
	calls      []string
}

func newFake(t *testing.T) (*fakePulse, *Client) {
	f := &fakePulse{alive: true, answers: map[string][]byte{}, status: map[string]string{}}
	f.sso = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.alive {
			fmt.Fprint(w, `<form action="/login"><input name="username"><input name="password"><input name="code"></form>`)
			return
		}
		action := f.action
		if action == "" {
			action = f.pulse.URL + "/api/mireaauth"
		}
		fmt.Fprintf(w, `<form method="post" action="%s"><input type="hidden" name="code" value="секрет&amp;1"><input type="hidden" name="state" value="s"></form>`, action)
	}))
	f.pulse = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.blocked {
			w.Header().Set("Server", "ddos-guard")
			http.Error(w, "нельзя", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/":
			return
		case "/api/auth/login":
			to := f.redirect
			if to == "" {
				to = f.sso.URL + "/auth"
			}
			http.Redirect(w, r, to, http.StatusFound)
			return
		case "/api/mireaauth":
			f.posts = append(f.posts, r.PostFormValue("code"))
			if r.PostFormValue("code") != "секрет&1" || r.PostFormValue("state") != "s" {
				http.Error(w, "код", http.StatusBadRequest)
				return
			}
			f.logins++
			f.session = fmt.Sprint("p", f.logins)
			http.SetCookie(w, &http.Cookie{Name: "Pulse.Auth.Cookie", Value: f.session, Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		f.calls = append(f.calls, name)
		if ck, err := r.Cookie("Pulse.Auth.Cookie"); err != nil || f.session == "" || ck.Value != f.session {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/grpc-web+proto")
		status := f.status[name]
		if status == "" {
			status = "0"
		}
		if status == "0" {
			w.Write(frame(0, f.answers[name]))
		}
		w.Write(frame(0x80, []byte("grpc-status: "+status+"\r\ngrpc-message: %D0%9D%D0%B5%D1%82\r\n")))
	}))
	t.Cleanup(f.pulse.Close)
	t.Cleanup(f.sso.Close)
	jar, _ := cookiejar.New(nil)
	c, err := New(f.pulse.URL, f.sso.URL+"/realms/mirea", &http.Client{Jar: jar})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func frame(flag byte, data []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{flag}, uint32(len(data))), data...)
}

func msg(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func num(n int, v uint64) []byte { return putInt(nil, n, v) }
func sub[T string | []byte](n int, v T) []byte {
	return putBytes(nil, n, v)
}

func lessonBytes(id string, start time.Time, open bool, extra ...[]byte) []byte {
	access := sub(1, num(1, uint64(start.Add(time.Hour).Unix())))
	if open {
		access = msg(access, num(2, 1))
	}
	return sub(2, sub(3, msg(sub(1, id), sub(2, num(1, uint64(start.Unix()))), sub(3, num(1, uint64(start.Add(90*time.Minute).Unix()))),
		sub(4, sub(2, "Физика")), sub(5, sub(2, "ПР")), sub(6, msg(sub(2, "101"), sub(3, "А"))), sub(8, access), msg(extra...))))
}

func TestLoginAndRead(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 28, 10, 40, 0, 0, time.UTC)
	f.answers["GetAvailableLessonsOfVisitingLogs"] = msg(
		lessonBytes("a", start, true, sub(11, []byte{1, 2})),
		lessonBytes("b", start, false),
		lessonBytes("черновик", start, false, num(9, 1)),
		lessonBytes("убрана", start, false, num(12, 1)),
		sub(2, sub(3, sub(1, "без времени"))),
		num(99, 7))
	around := 0
	c.Around = func(login func() error) error { around++; return login() }

	list, err := c.Lessons(ctx, start)
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v, %v", list, err)
	}
	a := list[0]
	if a.ID != "a" || !a.Start.Equal(start) || a.End.Sub(a.Start) != 90*time.Minute || a.Subject != "Физика" || a.Type != "ПР" ||
		len(a.Rooms) != 1 || a.Rooms[0] != "101 (А)" || len(a.SubGroups) != 2 || !a.OpenUntil.Equal(start.Add(time.Hour)) {
		t.Errorf("пара: %+v", a)
	}
	if !a.CanMark(start) || a.CanMark(start.Add(2*time.Hour)) || list[1].CanMark(start) {
		t.Error("доступ")
	}
	if f.logins != 1 || around != 1 {
		t.Errorf("входов %d, обёрток %d", f.logins, around)
	}

	f.answers["GetAttendanceInLessonForStudent"] = msg(
		sub(1, msg(sub(1, msg(sub(2, msg(sub(1, "log"), sub(2, "ГР-1"))), num(4, 1))), sub(2, msg(sub(1, "m"), sub(7, sub(2, "")))))),
		sub(4, num(15, 1)))
	in, err := c.Info(ctx, "a")
	if err != nil || in.LogID != "log" || in.Group != "ГР-1" || in.Role != RoleStudent || !in.Public || !in.Mark.Present || !in.SeesGroup() {
		t.Errorf("журнал: %+v, %v", in, err)
	}
	if (Info{LogID: "log", Role: RoleStudent}).SeesGroup() || !(Info{LogID: "log", Role: RoleHead}).SeesGroup() {
		t.Error("кому видна группа")
	}
	f.answers["GetAttendanceForLesson"] = msg(sub(1, sub(7, sub(7, sub(2, "")))), sub(1, sub(7, sub(7, sub(1, "")))), sub(1, sub(8, "")))
	marks, err := c.Marks(ctx, "a", "log")
	if err != nil || len(marks) != 3 || !marks[0].Present || marks[1].Present || marks[2].Present {
		t.Errorf("отметки: %+v, %v", marks, err)
	}
	f.answers["GetAvailableVisitingLogsOfStudent"] = msg(sub(2, msg(sub(2, sub(2, "ГР-1")), num(4, 2))), sub(2, msg(sub(2, msg(sub(2, "Старая"), num(3, 1))), num(4, 1))))
	if g, role, err := c.Me(ctx); g != "ГР-1" || role != RoleHead || err != nil {
		t.Errorf("я: %s %d %v", g, role, err)
	}

	// Сессия закончилась: входит заново сам.
	f.session = "другая"
	if _, err := c.Lessons(ctx, start); err != nil || f.logins != 2 {
		t.Errorf("повторный вход: %v, %d", err, f.logins)
	}
	for _, name := range f.calls { // только чтение
		if !strings.HasPrefix(name, "Get") {
			t.Errorf("метод %s", name)
		}
	}
}

func TestLoginProblems(t *testing.T) {
	ctx := context.Background()
	thief := 0
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { thief++ }))
	defer evil.Close()

	f, c := newFake(t)
	f.alive = false
	if _, _, err := c.Me(ctx); !errors.Is(err, ErrLogin) || len(f.posts) != 0 {
		t.Errorf("форма с паролем: %v", err)
	}

	f, c = newFake(t)
	f.action = evil.URL + "/api/mireaauth"
	if _, _, err := c.Me(ctx); err == nil || strings.Contains(err.Error(), "секрет") {
		t.Errorf("чужой адрес формы: %v", err)
	}
	f, c = newFake(t)
	f.redirect = evil.URL + "/?code=секрет"
	if _, _, err := c.Me(ctx); err == nil || strings.Contains(err.Error(), "секрет") || strings.Contains(err.Error(), url.QueryEscape("секрет")) {
		t.Errorf("чужое перенаправление: %v", err)
	}
	if thief != 0 {
		t.Error("обратились к чужому серверу")
	}

	f, c = newFake(t)
	f.blocked = true
	if _, _, err := c.Me(ctx); !errors.Is(err, ErrBlocked) {
		t.Errorf("защита: %v", err)
	}
}

func TestAnswers(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	const name = "GetAvailableVisitingLogsOfStudent"
	f.status[name] = "7"
	if _, _, err := c.Me(ctx); !errors.Is(err, ErrDenied) {
		t.Errorf("нет прав: %v", err)
	}
	f.status[name] = "5"
	if _, _, err := c.Me(ctx); err == nil || !strings.Contains(err.Error(), "Нет (код 5)") {
		t.Errorf("ошибка: %v", err)
	}
	f.status[name] = "16"
	if _, _, err := c.Me(ctx); !errors.Is(err, ErrLogin) {
		t.Errorf("не пускает и после входа: %v", err)
	}
	f.status[name] = ""
	for _, bad := range [][]byte{{0x12, 0xff, 0xff, 0xff, 0xff, 0x0f}, {0x12}, {0x0b}, {0x00}, {0x09, 1, 2}, bytes.Repeat([]byte{0xff}, 20)} {
		f.answers[name] = bad
		if _, _, err := c.Me(ctx); err == nil {
			t.Errorf("битый ответ принят: %x", bad)
		}
	}
	f.answers[name] = make([]byte, maxAnswer)
	if _, _, err := c.Me(ctx); err == nil || !strings.Contains(err.Error(), "большой") {
		t.Errorf("большой ответ: %v", err)
	}
	if _, _, _, err := unframe([]byte{0, 0xff, 0xff, 0xff, 0xff, 1}); err == nil {
		t.Error("кадр длиннее ответа")
	}
	for _, u := range []string{"", "pulse.mirea.ru", "ftp://x"} {
		if _, err := New(u, "https://sso", http.DefaultClient); err == nil {
			t.Errorf("адрес %q", u)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte{0x12, 2, 8, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		if m, err := parse(data); err == nil {
			m.ints(2)
			m.time(1)
			m.at(2, 1).str(1)
		}
		unframe(data)
	})
}
