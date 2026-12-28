package bot

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

const webToken = "123456:TEST"

// signInit подписывает данные запуска так, как это делает Telegram.
func signInit(id int64, name string, at time.Time) string {
	user := fmt.Sprintf(`{"id":%d,"first_name":%q}`, id, name)
	date := fmt.Sprint(at.Unix())
	m := func(key []byte, s string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(s))
		return h.Sum(nil)
	}
	hash := hex.EncodeToString(m(m([]byte("WebAppData"), webToken), "auth_date="+date+"\nuser="+user))
	return url.Values{"auth_date": {date}, "user": {user}, "hash": {hash}}.Encode()
}

type webClient struct {
	t *testing.T
	h http.Handler
}

func (c webClient) do(id int64, method, path, body string) (int, map[string]any) {
	c.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if id != 0 {
		r.Header.Set("Authorization", "tma "+signInit(id, "Аня", time.Now()))
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		c.t.Fatalf("%s %s: не JSON (%d): %q", method, path, w.Code, w.Body.String())
	}
	return w.Code, out
}

func newWebTest(t *testing.T) (*Bot, *[]sent, *fakeSDO, webClient) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	b.cfg.TelegramToken = webToken
	b.cfg.WebAppURL = "https://app.example"
	b.cfg.Editors = []int64{555}
	b.checkNow = make(chan struct{}, 1)
	return b, out, f, webClient{t, b.webHandler()}
}

func TestWebAccess(t *testing.T) {
	b, _, _, c := newWebTest(t)
	b.cfg.GroupChatID = 0 // без чата /api/pin отвечает отказом и не обращается к Telegram
	routes := []struct {
		method, path string
		need         access
	}{
		{"GET", "/api/state", forAll}, {"GET", "/api/schedule?from=20261222&days=7", forAll}, {"GET", "/api/feed", forAll}, {"GET", "/api/releases", forAll},
		{"GET", "/api/subjects", forAll}, {"GET", "/api/subject?title=x", forAll}, {"GET", "/api/teachers?q=x", forAll}, {"GET", "/api/teacher/0", forAll},
		{"POST", "/api/deadlines", forMember}, {"GET", "/api/tickets", forAll}, {"POST", "/api/tickets", forMember}, {"POST", "/api/tickets/1/reply", forAll}, {"POST", "/api/deadlines/1", forAll}, {"POST", "/api/deadlines/1/delete", forAll}, {"POST", "/api/deadlines/close", forAll},
		{"GET", "/api/rules", forMember}, {"POST", "/api/rules", forMember}, {"POST", "/api/rules/parse", forMember}, {"POST", "/api/rules/confirm", forMember},
		{"GET", "/api/grades", forAdmin}, {"GET", "/api/courses", forAdmin}, {"GET", "/api/notifications", forAdmin},
		{"GET", "/api/status", forAdmin}, {"GET", "/api/report", forAdmin}, {"POST", "/api/check", forAdmin},
		{"POST", "/api/pin", forAdmin}, {"POST", "/api/cookie", forAdmin}, {"POST", "/api/sso", forAdmin},
	}
	for _, r := range routes {
		if code, _ := c.do(0, r.method, r.path, "{}"); code != 401 {
			t.Errorf("%s без подписи: %d", r.path, code)
		}
		for id, level := range map[int64]access{999: forAll, 555: forMember, adminID: forAdmin} {
			code, _ := c.do(id, r.method, r.path, "{}")
			if denied := code == 403; denied != (level < r.need) {
				t.Errorf("%s %s от %d: код %d", r.method, r.path, id, code)
			}
			if code >= 500 {
				t.Errorf("%s %s от %d: код %d", r.method, r.path, id, code)
			}
		}
	}
	// Подпись суточной давности больше не подходит.
	r := httptest.NewRequest("GET", "/api/state", nil)
	r.Header.Set("Authorization", "tma "+signInit(adminID, "x", time.Now().Add(-25*time.Hour)))
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "открой заново") {
		t.Errorf("старая подпись: %d %s", w.Code, w.Body)
	}
}

func TestWebDeadlines(t *testing.T) {
	b, out, f, c := newWebTest(t)
	b.checkDeadlines(context.Background())
	f.mu.Lock()
	f.events[7] = time.Now().Add(5 * time.Hour).Unix()
	f.mu.Unlock()
	b.checkDeadlines(context.Background())
	take(out)

	for name, body := range map[string]string{
		"не JSON":      `x`,
		"без имени":    `{"date":"2099-01-01","name":"  "}`,
		"прошло":       `{"date":"2020-01-01","name":"x"}`,
		"далеко":       `{"date":"2099-01-01","name":"x"}`,
		"не дата":      `{"date":"2026-02-31","name":"x"}`,
		"длинно":       `{"date":"2026-12-31","name":"` + strings.Repeat("я", 201) + `"}`,
		"длинный курс": `{"date":"2026-12-31","name":"x","course":"` + strings.Repeat("я", maxCourseLen+1) + `"}`,
	} {
		if code, r := c.do(555, "POST", "/api/deadlines", body); code != 400 || r["error"] == "" {
			t.Errorf("%s: %d %v", name, code, r)
		}
	}

	date := time.Now().In(b.cfg.Location).AddDate(0, 0, 10).Format("2006-01-02")
	code, d := c.do(555, "POST", "/api/deadlines", `{"date":"`+date+`","clock":"18:30","course":"Физика","name":"Реферат <b>","shared":true}`)
	if code != 200 || d["n"] != 1.0 || d["clock"] != "18:30" || d["addedBy"] != "Аня" {
		t.Fatalf("добавление: %d %v", code, d)
	}
	msgs := take(out)
	if len(msgs) != 1 || msgs[0].chat != groupID || !strings.Contains(msgs[0].text, "Реферат &lt;b&gt;") {
		t.Fatalf("объявление в группе: %+v", msgs)
	}

	b.rememberMember(999)
	_, st := c.do(999, "GET", "/api/state", "")
	if ds := st["deadlines"].([]any); len(ds) != 2 || ds[0].(map[string]any)["n"] != nil {
		t.Fatalf("дедлайны: %v", ds)
	}
	if u := st["user"].(map[string]any); u["admin"] != false || u["editor"] != false {
		t.Errorf("права чужого: %v", u)
	}

	// Изменение: группа узнаёт, что было раньше; пустая правка никого не беспокоит.
	later := time.Now().In(b.cfg.Location).AddDate(0, 0, 12).Format("2006-01-02")
	edit := `{"date":"` + later + `","clock":"10:00","course":"","name":"Доклад"}`
	if code, d := c.do(555, "POST", "/api/deadlines/1", edit); code != 200 || d["name"] != "Доклад" || d["clock"] != "10:00" || d["course"] != noCourse {
		t.Errorf("изменение: %d %v", code, d)
	}
	if msgs := take(out); len(msgs) != 1 || !strings.Contains(msgs[0].text, "Дедлайн изменён") || !strings.Contains(msgs[0].text, "было: ") ||
		!strings.Contains(msgs[0].text, "Физика — Реферат &lt;b&gt;") {
		t.Errorf("изменение в группе: %+v", msgs)
	}
	c.do(555, "POST", "/api/deadlines/1", edit)
	if msgs := take(out); len(msgs) != 0 {
		t.Errorf("ничего не изменилось, а бот написал: %+v", msgs)
	}
	if code, _ := c.do(555, "POST", "/api/deadlines/1", `{"date":"2020-01-01","name":"x"}`); code != 400 {
		t.Errorf("прошедший срок: %d", code)
	}
	if code, _ := c.do(555, "POST", "/api/deadlines/7", edit); code != 404 { // задание из СДО менять нельзя
		t.Errorf("изменение задания СДО: %d", code)
	}

	// Задание из СДО через приложение не удалить.
	if code, _ := c.do(555, "POST", "/api/deadlines/7/delete", "{}"); code != 404 {
		t.Errorf("удаление задания СДО: %d", code)
	}
	if code, _ := c.do(555, "POST", "/api/deadlines/1/delete", "{}"); code != 200 {
		t.Errorf("удаление: %d", code)
	}
	if msgs := take(out); len(msgs) != 1 || !strings.Contains(msgs[0].text, "Дедлайн отменён") {
		t.Errorf("отмена в группе: %+v", msgs)
	}

	// Лента: владелец видит и личные сообщения, остальные — только групповые.
	_, all := c.do(adminID, "GET", "/api/feed", "")
	_, pub := c.do(999, "GET", "/api/feed", "")
	if a, p := len(all["items"].([]any)), len(pub["items"].([]any)); a != 5 || p != 4 {
		t.Errorf("лента: владельцу %d, остальным %d", a, p)
	}
}

func TestWebSchedule(t *testing.T) {
	b, _, _, c := newWebTest(t)
	loc, cal := realSchedule(t)
	b.clock = func() time.Time { return time.Date(2026, 12, 14, 9, 30, 0, 0, loc) }
	b.store.Update(func(s *storage.State) { s.Lessons, s.ScheduleWeeks = cal.Lessons, cal.Weeks })

	_, r := c.do(999, "GET", "/api/schedule?from=20261214&days=7", "")
	days := r["days"].([]any)
	first := days[0].(map[string]any)
	block := first["blocks"].([]any)[0].(map[string]any)
	lesson := block["lessons"].([]any)[0].(map[string]any)
	if len(days) != 7 || first["week"] != "16 неделя" || block["from"] != "09:00" || lesson["type"] != "lecture" ||
		lesson["title"] != "Моделирование бизнес-процессов" || lesson["teacher"] != "Геращенко Людмила Андреевна" {
		t.Errorf("день: %v", first)
	}
	if _, r := c.do(999, "GET", "/api/schedule?from=20261214&days=9999", ""); len(r["days"].([]any)) != maxScheduleDays {
		t.Error("число дней не ограничено")
	}
	if code, _ := c.do(999, "GET", "/api/schedule?from=abc", ""); code != 400 {
		t.Errorf("плохая дата: %d", code)
	}

	_, st := c.do(999, "GET", "/api/state", "")
	s := st["session"].(map[string]any)
	if s["running"] != false || s["days"] != 9.0 || s["from"] != "20261223" || len(st["exams"].([]any)) == 0 {
		t.Errorf("сессия: %v, экзаменов %d", s, len(st["exams"].([]any)))
	}
	b.clock = func() time.Time { return time.Date(2027, 1, 31, 12, 0, 0, 0, loc) }
	_, st = c.do(999, "GET", "/api/state", "")
	if s := st["session"].(map[string]any); s["running"] != true || s["days"] != 2.0 { // 31 января и 1 февраля
		t.Errorf("идёт сессия: %v", s)
	}
}

func TestWebAdmin(t *testing.T) {
	b, _, f, c := newWebTest(t)
	b.store.Update(func(s *storage.State) {
		s.MoodleSession = "SECRET-COOKIE"
		s.Courses["1"] = &storage.Course{ID: 1, Name: "Физика", URL: "https://sdo/1", Activities: map[string]storage.Activity{
			"10": {ID: "10", Name: "Тест", Type: "quiz", Section: "Тема 2"}, "9": {ID: "9", Name: "Лекция", Type: "resource", Section: "Тема 1"}}}
		s.Grades["1"] = map[string]storage.GradeItem{"5": {Name: "Итог", Grade: "-", Range: "0–100", Total: true}, "10": {Name: "ДЗ", Grade: "12,5", Range: "0–20"}}
	})
	_, g := c.do(adminID, "GET", "/api/grades", "")
	items := g["courses"].([]any)[0].(map[string]any)["items"].([]any)
	if x := items[0].(map[string]any); x["grade"] != "12,5" || x["max"] != "20" || items[1].(map[string]any)["grade"] != nil {
		t.Errorf("оценки: %v", items)
	}
	_, cs := c.do(adminID, "GET", "/api/courses", "")
	secs := cs["courses"].([]any)[0].(map[string]any)["sections"].([]any)
	if secs[0].(map[string]any)["name"] != "Тема 1" {
		t.Errorf("порядок разделов: %v", secs)
	}
	f.mu.Lock()
	f.notifs = []string{`{"id":3,"subject":"Работа <b>оценена</b>","smallmessage":"","eventtype":"assign_notification","timecreated":1}`,
		`{"id":2,"subject":"Скоро срок","eventtype":"assign_due_soon","timecreated":1}`}
	f.mu.Unlock()
	_, n := c.do(adminID, "GET", "/api/notifications", "")
	ns := n["items"].([]any)
	if len(ns) != 2 || ns[0].(map[string]any)["subject"] != "Работа оценена" || ns[1].(map[string]any)["reminder"] != true {
		t.Errorf("уведомления: %v", ns)
	}
	for _, p := range []string{"/api/status", "/api/report", "/api/state", "/api/feed"} {
		code, r := c.do(adminID, "GET", p, "")
		raw, _ := json.Marshal(r)
		if code != 200 || strings.Contains(string(raw), "SECRET-COOKIE") || strings.Contains(string(raw), webToken) {
			t.Errorf("%s: код %d или секрет в ответе", p, code)
		}
	}

	// Рабочая cookie сохраняется, нерабочая — нет.
	if code, r := c.do(adminID, "POST", "/api/cookie", `{"value":"MoodleSession=fresh; "}`); code != 200 {
		t.Fatalf("cookie: %d %v", code, r)
	}
	saved := func() (v string) { b.store.View(func(s *storage.State) { v = s.MoodleSession }); return }
	if saved() != "fresh" || len(b.checkNow) != 1 {
		t.Errorf("cookie не сохранена или проверка не запущена: %q", saved())
	}
	f.mu.Lock()
	f.alive = false
	f.mu.Unlock()
	code, r := c.do(adminID, "POST", "/api/cookie", `{"value":"dead"}`)
	if code != 422 || saved() != "fresh" || strings.Contains(r["error"].(string), "dead") {
		t.Errorf("нерабочая cookie: %d %v, сохранено %q", code, r, saved())
	}
	if code, _ := c.do(adminID, "POST", "/api/sso", `{"value":" "}`); code != 400 {
		t.Errorf("пустая SSO: %d", code)
	}
	f.mu.Lock()
	f.ssoAlive = true
	f.mu.Unlock()
	if code, r := c.do(adminID, "POST", "/api/sso", `{"value":"KEYCLOAK_IDENTITY=good"}`); code != 200 || saved() != "relogin1" {
		t.Errorf("SSO: %d %v, сессия %q", code, r, saved())
	}
}

func TestWebButtons(t *testing.T) {
	ft := &fakeTelegram{}
	srv := httptest.NewServer(http.HandlerFunc(ft.handler))
	defer srv.Close()
	api, err := tgbotapi.NewBotAPIWithClient("TOKEN", srv.URL+"/bot%s/%s", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, c := newWebTest(t)
	b.api, b.out = api, nil
	ctx := context.Background()
	start := func(chat *tgbotapi.Chat) string {
		b.handleMessage(ctx, &tgbotapi.Message{MessageID: 1, From: &tgbotapi.User{ID: 999}, Chat: chat, Text: "/start app",
			Entities: []tgbotapi.MessageEntity{{Type: "bot_command", Length: 6}}})
		return ft.last("sendMessage").Get("reply_markup")
	}
	private, group := &tgbotapi.Chat{ID: 999, Type: "private"}, &tgbotapi.Chat{ID: groupID, Type: "supergroup"}
	if m := start(private); !strings.Contains(m, `"web_app":{"url":"https://app.example"}`) || !strings.Contains(m, `"callback_data":"dl"`) {
		t.Errorf("кнопки в личке: %s", m)
	}
	// В группе Telegram кнопки web_app запрещает — там обычная ссылка.
	if m := start(group); strings.Contains(m, "web_app") || !strings.Contains(m, "https://t.me/test_bot?start=app") {
		t.Errorf("кнопки в группе: %s", m)
	}
	b.handleCallback(ctx, &tgbotapi.CallbackQuery{ID: "1", Data: "menu", From: &tgbotapi.User{ID: 999}, Message: &tgbotapi.Message{MessageID: 9, Chat: private}})
	if e := ft.last("editMessageText"); e == nil || !strings.Contains(e.Get("reply_markup"), "web_app") || e.Get("message_id") != "9" {
		t.Errorf("меню после нажатия: %v", e)
	}
	if code, r := c.do(adminID, "POST", "/api/pin", "{}"); code != 200 || !strings.Contains(ft.last("sendMessage").Get("reply_markup"), "?start=app") {
		t.Errorf("закреп: %d %v", code, r)
	}

	b.setMenuButton()
	if m := ft.last("setChatMenuButton").Get("menu_button"); !strings.Contains(m, `"type":"web_app"`) {
		t.Errorf("кнопка меню: %s", m)
	}
	b.cfg.WebAppURL = "" // приложение выключили — кнопка возвращается к обычной, лишних кнопок нет
	b.setMenuButton()
	if m := ft.last("setChatMenuButton").Get("menu_button"); m != `{"type":"default"}` {
		t.Errorf("кнопка меню после выключения: %s", m)
	}
	n := len(ft.path)
	b.setMenuButton()
	if len(ft.path) != n || strings.Contains(start(private), "web_app") || strings.Contains(start(group), "start=app") {
		t.Error("без WEBAPP_URL бот должен работать как раньше")
	}
}

func TestStartWebApp(t *testing.T) {
	b, out, _, _ := newWebTest(t)
	b.store.Update(func(s *storage.State) { s.MenuButtonURL = b.cfg.WebAppURL })
	b.cfg.WebAppListen = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.startWebApp(ctx)
	if len(take(out)) != 0 {
		t.Error("сервер должен был запуститься без сообщений")
	}
	b.cfg.WebAppListen = "127.0.0.1:999999"
	b.startWebApp(ctx) // занятый или неверный адрес не роняет бота
	if m := take(out); len(m) != 1 || !strings.Contains(m[0].text, "Приложение не запустилось") {
		t.Errorf("нет сообщения владельцу: %+v", m)
	}
}

// raw — GET-запрос, ответ на который может быть не JSON.
func (t *filesTest) raw(id int64, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Authorization", "tma "+signInit(id, "Аня", time.Now()))
	w := httptest.NewRecorder()
	t.c.h.ServeHTTP(w, r)
	return w
}
