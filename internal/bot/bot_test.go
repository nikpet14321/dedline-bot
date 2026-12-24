package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/config"
	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

const (
	adminID = int64(111)
	groupID = int64(-222)
)

type fakeSDO struct {
	mu     sync.Mutex
	events map[int64]int64 // id -> время дедлайна
	alive  bool

	ssoAlive bool // жива ли сессия SSO (cookie KEYCLOAK_IDENTITY=good)
	relogins int  // сколько раз бот зашёл в СДО через SSO

	notifs []string          // JSON уведомлений (новые первыми)
	grades map[string]string // id курса → HTML «Отчёта по пользователю»
}

func (f *fakeSDO) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/my/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.alive {
			http.Redirect(w, r, "/login/index.php", http.StatusSeeOther)
			return
		}
		io.WriteString(w, `<script>M.cfg={"sesskey":"K","userId":77};</script>`)
	})
	mux.HandleFunc("/grade/report/user/index.php", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		io.WriteString(w, f.grades[r.URL.Query().Get("id")])
	})
	mux.HandleFunc("/login/index.php", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "login")
	})
	// вход через SSO: /auth/oidc/ → SSO → форма с кодом → /auth/oidc/ (POST)
	mux.HandleFunc("/auth/oidc/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/realms/mirea/protocol/openid-connect/auth?redirect_uri="+url.QueryEscape("http://"+r.Host+"/auth/oidc/"), http.StatusSeeOther)
			return
		}
		r.ParseForm()
		if r.PostForm.Get("code") != "C" {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		f.alive = true
		f.relogins++
		http.SetCookie(w, &http.Cookie{Name: "MoodleSession", Value: fmt.Sprintf("relogin%d", f.relogins), Path: "/"})
		http.Redirect(w, r, "/my/", http.StatusSeeOther)
	})
	mux.HandleFunc("/realms/mirea/protocol/openid-connect/auth", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c, err := r.Cookie("KEYCLOAK_IDENTITY")
		if !f.ssoAlive || err != nil || c.Value != "good" {
			io.WriteString(w, `<form method="post" action="/auth/oidc/"><input type="hidden" name="error" value="login_required"></form>`)
			return
		}
		fmt.Fprintf(w, `<form method="post" action="%s"><input type="hidden" name="code" value="C"></form>`, r.URL.Query().Get("redirect_uri"))
	})
	mux.HandleFunc("/lib/ajax/service.php", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.alive {
			io.WriteString(w, `[{"error":true,"exception":{"errorcode":"servicerequireslogin","message":"x"}}]`)
			return
		}
		var req []struct {
			MethodName string `json:"methodname"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if len(req) > 0 && req[0].MethodName == "message_popup_get_popup_notifications" {
			io.WriteString(w, `[{"error":false,"data":{"notifications":[`+strings.Join(f.notifs, ",")+`],"unreadcount":0}}]`)
			return
		}
		var evs []string
		for id, ts := range f.events {
			evs = append(evs, fmt.Sprintf(`{"id":%d,"name":"Задание %d - срок сдачи","activityname":"Задание %d","eventtype":"due","timestart":%d,"url":"https://sdo/mod/assign/view.php?id=%d","course":{"id":1,"fullname":"Физика_Экзамен [I.26-27]"}}`, id, id, id, ts, id))
		}
		io.WriteString(w, `[{"error":false,"data":{"weeks":[{"days":[{"events":[`+strings.Join(evs, ",")+`]}]}]}}]`)
	})
	return mux
}

type sent struct {
	chat int64
	text string
	kb   *tgbotapi.InlineKeyboardMarkup
}

func newTestBot(t *testing.T, f *fakeSDO) (*Bot, *[]sent) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	loc, _ := time.LoadLocation("Europe/Moscow")
	cfg := &config.Config{AdminID: adminID, GroupChatID: groupID, MonthsAhead: 1, Location: loc}
	store, err := storage.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.Derive(derivePlaces)
	client, _ := sdo.New(srv.URL)
	client.SetSession("s")
	client.SetSSOURL(srv.URL + "/realms/mirea")
	var out []sent
	b := &Bot{cfg: cfg, store: store, sdo: client, out: func(c int64, s string, kb *tgbotapi.InlineKeyboardMarkup) { out = append(out, sent{c, s, kb}) }}
	return b, &out
}

func take(out *[]sent) []sent {
	r := *out
	*out = nil
	return r
}

func TestDeadlineFlow(t *testing.T) {
	now := time.Now()
	// Все дедлайны в этом месяце, чтобы попасть в окно MonthsAhead=1: берём «через 2 часа» и т.п.
	f := &fakeSDO{alive: true, events: map[int64]int64{
		1: now.Add(2 * time.Hour).Unix(), // уже внутри порога 3ч — на старте напоминать не надо
	}}
	b, out := newTestBot(t, f)
	ctx := context.Background()

	// 1. Первый запуск: в группу ничего, админу «подключена».
	b.checkDeadlines(ctx)
	msgs := take(out)
	if len(msgs) != 1 || msgs[0].chat != adminID || !strings.Contains(msgs[0].text, "СДО подключена") {
		t.Fatalf("первый запуск: %+v", msgs)
	}

	// 2. Повторная проверка без изменений — тишина.
	b.checkDeadlines(ctx)
	if msgs := take(out); len(msgs) != 0 {
		t.Fatalf("без изменений не должно быть сообщений: %+v", msgs)
	}

	// 3. Новое задание — сообщение в группу.
	f.mu.Lock()
	f.events[2] = now.Add(5 * time.Hour).Unix()
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	msgs = take(out)
	if len(msgs) != 1 || msgs[0].chat != groupID || !strings.Contains(msgs[0].text, "Новое задание") || !strings.Contains(msgs[0].text, "Задание 2") {
		t.Fatalf("новое задание: %+v", msgs)
	}

	// 4. Срок перенесли так, что до него меньше часа — сообщение о переносе, без лишнего напоминания.
	f.mu.Lock()
	f.events[2] = now.Add(40 * time.Minute).Unix()
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	msgs = take(out)
	if len(msgs) != 1 || !strings.Contains(msgs[0].text, "Перенесён срок") || !strings.Contains(msgs[0].text, "было:") {
		t.Fatalf("перенос: %+v", msgs)
	}

	// 5. Задание пропало из календаря — админу.
	f.mu.Lock()
	delete(f.events, 2)
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	msgs = take(out)
	if len(msgs) != 1 || msgs[0].chat != adminID || !strings.Contains(msgs[0].text, "Пропали") {
		t.Fatalf("удаление: %+v", msgs)
	}

	// 6. Сессия умерла — одно предупреждение админу, повтор не спамит.
	f.mu.Lock()
	f.alive = false
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	b.checkDeadlines(ctx)
	msgs = take(out)
	if len(msgs) != 1 || msgs[0].chat != adminID || !strings.Contains(msgs[0].text, "Сессия СДО истекла") {
		t.Fatalf("истекшая сессия: %+v", msgs)
	}

	// 7. Сессия ожила — админу «снова работает».
	f.mu.Lock()
	f.alive = true
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	msgs = take(out)
	if len(msgs) != 1 || !strings.Contains(msgs[0].text, "снова работает") {
		t.Fatalf("восстановление: %+v", msgs)
	}
}

func TestReminders(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	ctx := context.Background()
	now := time.Now()

	d := &storage.Deadline{ID: 7, Name: "Курсовая", Course: "Физика", Kind: "due", Time: now.Add(10 * 24 * time.Hour).Unix(), Sent: map[string]bool{}}
	b.store.Update(func(s *storage.State) { s.Deadlines["7"] = d })

	setLeft := func(left time.Duration) {
		b.store.Update(func(s *storage.State) { s.Deadlines["7"].Time = time.Now().Add(left).Unix() })
	}
	expect := func(step, title string) {
		t.Helper()
		b.sendReminders(ctx)
		msgs := take(out)
		if title == "" {
			if len(msgs) != 0 {
				t.Fatalf("%s: лишнее напоминание: %+v", step, msgs)
			}
			return
		}
		if len(msgs) != 1 || msgs[0].chat != groupID || !strings.Contains(msgs[0].text, title) {
			t.Fatalf("%s: ожидалось «%s», получено %+v", step, title, msgs)
		}
	}

	expect("10 дней", "")
	setLeft(6*24*time.Hour + 23*time.Hour)
	expect("7 дней", "Осталась неделя")
	expect("7 дней повтор", "")
	setLeft(2*24*time.Hour + 20*time.Hour)
	expect("3 дня", "Осталось 3 дня")
	// бот лежал и пропустил порог 1 день — сразу самое срочное, без пачки старых
	setLeft(2*time.Hour + 50*time.Minute)
	expect("3 часа", "Осталось 3 часа")
	expect("3 часа повтор", "")
	setLeft(55 * time.Minute)
	expect("1 час", "Остался 1 час")
	setLeft(-time.Minute)
	expect("прошёл", "")
}

func TestHumanLeftAndSplit(t *testing.T) {
	cases := map[time.Duration]string{
		2*24*time.Hour + 5*time.Hour: "2 дн. 5 ч",
		3 * 24 * time.Hour:           "3 дн.",
		3*time.Hour + 10*time.Minute: "3 ч 10 мин",
		25 * time.Minute:             "25 мин",
	}
	for d, want := range cases {
		if got := humanLeft(d); got != want {
			t.Errorf("humanLeft(%v) = %q, want %q", d, got, want)
		}
	}
	long := strings.Repeat("строка текста\n", 1000)
	parts := splitMessage(long, 4000)
	if strings.Join(parts, "") != long {
		t.Fatal("splitMessage потерял текст")
	}
	for _, p := range parts {
		if n := len([]rune(p)); n > 4000 {
			t.Fatalf("кусок длиной %d", n)
		}
	}
}

func TestJitter(t *testing.T) {
	d := 10 * time.Minute
	if got := jitterDur(d, 0); got != d {
		t.Fatalf("без разброса интервал должен быть ровным: %v", got)
	}
	lo, hi := d, d
	for i := 0; i < 2000; i++ {
		got := jitterDur(d, 0.3)
		if got < 7*time.Minute || got > 13*time.Minute {
			t.Fatalf("интервал вне ±30%%: %v", got)
		}
		lo, hi = min(lo, got), max(hi, got)
	}
	if hi-lo < 4*time.Minute {
		t.Fatalf("разброс подозрительно маленький: %v..%v", lo, hi)
	}
	if got := jitterDur(d, 5); got < d/10 {
		t.Fatalf("слишком большой разброс должен ограничиваться: %v", got)
	}
}

func TestAutoReloginViaSSO(t *testing.T) {
	f := &fakeSDO{alive: false, ssoAlive: true, events: map[int64]int64{1: time.Now().Add(48 * time.Hour).Unix()}}
	b, out := newTestBot(t, f)
	ctx := context.Background()
	b.sdo.SetSSO("good")

	// Сессия СДО умерла, SSO жива: бот сам перезаходит и владельца не беспокоит.
	b.checkDeadlines(ctx)
	if f.relogins != 1 {
		t.Fatalf("ожидался один перезаход, было %d", f.relogins)
	}
	for _, m := range take(out) {
		if strings.Contains(m.text, "Сессия СДО истекла") {
			t.Fatalf("при живой SSO не надо писать про истёкшую сессию: %q", m.text)
		}
	}
	var st storage.State
	b.store.View(func(s *storage.State) { st = *s })
	if st.MoodleSession != "relogin1" || st.SessionDead || st.LastRelogin.IsZero() {
		t.Fatalf("новая сессия не сохранена: %+v", st.MoodleSession)
	}
	if !strings.Contains(b.statusText(), "последний перезаход") {
		t.Fatalf("статус: %s", b.statusText())
	}

	// SSO умерла: проверка SSO предупреждает владельца один раз.
	f.mu.Lock()
	f.ssoAlive = false
	f.mu.Unlock()
	b.checkSSO(ctx)
	b.checkSSO(ctx)
	got := take(out)
	if len(got) != 1 || got[0].chat != adminID || !strings.Contains(got[0].text, "Сессия SSO истекла") {
		t.Fatalf("ожидалось одно предупреждение про SSO: %+v", got)
	}

	// Теперь и сессия СДО умерла: перезайти нельзя — пишем владельцу как раньше.
	f.mu.Lock()
	f.alive = false
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	got = take(out)
	if f.relogins != 1 || len(got) == 0 || !strings.Contains(got[0].text, "Сессия СДО истекла") {
		t.Fatalf("relogins=%d, сообщения: %+v", f.relogins, got)
	}
	if !strings.Contains(b.statusText(), "сессия SSO истекла") {
		t.Fatalf("статус: %s", b.statusText())
	}
}
