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
	"dedline-bot/internal/storage"
)

func allButtons(kb *tgbotapi.InlineKeyboardMarkup) []tgbotapi.InlineKeyboardButton {
	var out []tgbotapi.InlineKeyboardButton
	if kb == nil {
		return nil
	}
	for _, r := range kb.InlineKeyboard {
		out = append(out, r...)
	}
	return out
}

func checkCallbackData(t *testing.T, kb *tgbotapi.InlineKeyboardMarkup) {
	t.Helper()
	for _, b := range allButtons(kb) {
		if b.CallbackData != nil && len(*b.CallbackData) > 64 {
			t.Errorf("callback_data длиннее 64 байт: %q", *b.CallbackData)
		}
		if b.CallbackData == nil && b.URL == nil {
			t.Errorf("кнопка %q без действия", b.Text)
		}
	}
}

func TestDayAndWeekKeyboards(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Moscow")
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, loc) // вторник
	kb := dayKeyboard(now, now)
	checkCallbackData(t, kb)
	r := kb.InlineKeyboard[0]
	if r[0].Text != "◀️ пн 14.12" || *r[0].CallbackData != "d:20261214" {
		t.Errorf("назад: %q %q", r[0].Text, *r[0].CallbackData)
	}
	if r[1].Text != "· Сегодня ·" || r[2].Text != "ср 16.12 ▶️" {
		t.Errorf("середина/вперёд: %q %q", r[1].Text, r[2].Text)
	}
	if *kb.InlineKeyboard[1][0].CallbackData != "w:20261214" {
		t.Errorf("неделя: %q", *kb.InlineKeyboard[1][0].CallbackData)
	}

	wk := weekKeyboard(mondayOf(now), now)
	checkCallbackData(t, wk)
	nav := wk.InlineKeyboard[0]
	if nav[0].Text != "◀️ 07–13.12" || nav[1].Text != "· Эта неделя ·" || nav[2].Text != "21–27.12 ▶️" {
		t.Errorf("навигация недели: %q | %q | %q", nav[0].Text, nav[1].Text, nav[2].Text)
	}
	days := wk.InlineKeyboard[1]
	if len(days) != 6 || days[1].Text != "•Вт•" || *days[1].CallbackData != "d:20261215" {
		t.Errorf("дни недели: %+v", days)
	}
	// неделя на стыке месяцев
	if got := weekRange(time.Date(2026, 12, 28, 0, 0, 0, 0, loc)); got != "28.12–03.01" {
		t.Errorf("weekRange = %q", got)
	}
	checkCallbackData(t, menuKeyboard(true, true))
}

func TestCourseAbbrAndButtons(t *testing.T) {
	cases := map[string]string{
		"Алгоритмы и структуры данных":                  "АиСД",
		"Архитектура компьютера и операционные системы": "АКиОС",
		"Введение в профессиональную деятельность":      "ВвПД",
		"Информатика": "Информатика",
	}
	for in, want := range cases {
		if got := courseAbbr(in); got != want {
			t.Errorf("courseAbbr(%q) = %q, want %q", in, got, want)
		}
	}

	loc, _ := time.LoadLocation("Europe/Moscow")
	ds := []*storage.Deadline{
		{Name: "Практическое задание 3", Course: "Алгоритмы и структуры данных", Kind: "due", URL: "https://sdo/1", Time: time.Date(2026, 12, 12, 23, 59, 0, 0, loc).Unix()},
		{Name: "Итоговый тест", Course: "Физика", Kind: "close", URL: "https://sdo/2", Time: time.Date(2026, 12, 13, 12, 0, 0, 0, loc).Unix()},
		{Name: "Без ссылки", Course: "Физика", Kind: "due", Time: time.Date(2026, 12, 14, 12, 0, 0, 0, loc).Unix()},
	}
	rows := deadlineButtons(ds, loc, 5)
	if len(rows) != 2 {
		t.Fatalf("ожидалось 2 кнопки (без ссылки пропускаем), получено %d", len(rows))
	}
	if rows[0][0].Text != "📝 12.12 · АиСД — Практическое задание 3" || *rows[0][0].URL != "https://sdo/1" {
		t.Errorf("кнопка: %q", rows[0][0].Text)
	}
	if !strings.HasPrefix(rows[1][0].Text, "🧪 13.12 · Физика") {
		t.Errorf("кнопка теста: %q", rows[1][0].Text)
	}
}

// Уведомление о новом задании приходит с кнопкой-ссылкой и кнопкой «Все дедлайны».
func TestNotificationHasButtons(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	ctx := context.Background()
	b.checkDeadlines(ctx)
	take(out)

	f.mu.Lock()
	f.events[5] = time.Now().Add(6 * time.Hour).Unix()
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	msgs := take(out)
	if len(msgs) != 1 || msgs[0].kb == nil {
		t.Fatalf("нет кнопок: %+v", msgs)
	}
	btns := allButtons(msgs[0].kb)
	if len(btns) != 2 || btns[0].URL == nil || !strings.Contains(*btns[0].URL, "id=5") || *btns[1].CallbackData != "dl" {
		t.Fatalf("кнопки: %+v", btns)
	}
}

// fakeTelegram записывает запросы к Bot API.
type fakeTelegram struct {
	mu   sync.Mutex
	reqs []url.Values
	path []string

	nextID  int               // message_id для следующего sendMessage
	failing map[string]string // метод → текст ошибки, которой ответить
	members map[string]bool   // user_id тех, кто состоит в группе
}

func (f *fakeTelegram) handler(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(1 << 20)
	r.ParseForm()
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Form)
	f.path = append(f.path, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	f.mu.Unlock()
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	f.mu.Lock()
	failMsg, fail := f.failing[method]
	f.nextID++
	id := 100 + f.nextID
	f.mu.Unlock()
	switch {
	case fail:
		fmt.Fprintf(w, `{"ok":false,"error_code":400,"description":%q}`, failMsg)
	case method == "getMe":
		io.WriteString(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"t","username":"test_bot"}}`)
	case method == "getChatMember":
		fmt.Fprintf(w, `{"ok":true,"result":{"status":%q}}`, map[bool]string{true: "member", false: "left"}[f.members[r.Form.Get("user_id")]])
	case method == "sendMessage":
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":0,"chat":{"id":%s,"type":"group"}}}`, id, r.Form.Get("chat_id"))
	default:
		io.WriteString(w, `{"ok":true,"result":true}`)
	}
}

func (f *fakeTelegram) last(method string) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.path) - 1; i >= 0; i-- {
		if f.path[i] == method {
			return f.reqs[i]
		}
	}
	return nil
}

func TestCallbackEditsMessage(t *testing.T) {
	ft := &fakeTelegram{}
	srv := httptest.NewServer(http.HandlerFunc(ft.handler))
	defer srv.Close()
	api, err := tgbotapi.NewBotAPIWithClient("TOKEN", srv.URL+"/bot%s/%s", srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	loc, cal := realSchedule(t)
	store, _ := storage.Open(filepath.Join(t.TempDir(), "state.json"))
	store.Update(func(s *storage.State) {
		s.Lessons = cal.Lessons
		s.ScheduleWeeks = cal.Weeks
	})
	b := &Bot{cfg: &config.Config{AdminID: 111, Location: loc, SDOURL: "https://sdo"}, api: api, store: store}

	press := func(data string, from int64) {
		b.handleCallback(context.Background(), &tgbotapi.CallbackQuery{
			ID: "cb", Data: data, From: &tgbotapi.User{ID: from},
			Message: &tgbotapi.Message{MessageID: 42, Chat: &tgbotapi.Chat{ID: -5, Type: "supergroup"}},
		})
	}

	press("d:20261215", 7)
	edit := ft.last("editMessageText")
	if edit == nil {
		t.Fatal("сообщение не отредактировано")
	}
	if edit.Get("message_id") != "42" || !strings.Contains(edit.Get("text"), "Вторник, 15 декабря") || edit.Get("parse_mode") != "HTML" {
		t.Errorf("редактирование: id=%s text=%q", edit.Get("message_id"), edit.Get("text"))
	}
	var markup tgbotapi.InlineKeyboardMarkup
	if err := json.Unmarshal([]byte(edit.Get("reply_markup")), &markup); err != nil || len(markup.InlineKeyboard) == 0 {
		t.Errorf("нет кнопок после нажатия: %v %q", err, edit.Get("reply_markup"))
	}
	if ft.last("answerCallbackQuery") == nil {
		t.Error("нажатие не подтверждено (крутилка на кнопке не исчезнет)")
	}

	press("w:20261222", 7) // любой день недели → неделя с понедельника
	if txt := ft.last("editMessageText").Get("text"); !strings.Contains(txt, "Неделя 21–27 декабря") {
		t.Errorf("неделя: %q", txt)
	}

	// чужой человек жмёт «Проверить» — отказ без редактирования
	n := len(ft.path)
	press("chk", 7)
	if ft.last("answerCallbackQuery").Get("text") == "" || len(ft.path) != n+1 {
		t.Error("кнопка владельца сработала у чужого")
	}
}
