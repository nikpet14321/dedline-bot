package bot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/config"
	"dedline-bot/internal/storage"
)

func TestQuietHoursSetting(t *testing.T) {
	cases := []struct {
		in       string
		from, to int
		bad      bool
	}{
		{"23-8", 23 * 60, 8 * 60, false},
		{"23:30-07:45", 23*60 + 30, 7*60 + 45, false},
		{"off", 0, 0, false},
		{"0-24", 0, 0, false},
		{"23", 0, 0, true},
		{"25-8", 0, 0, true},
	}
	for _, c := range cases {
		from, to, err := config.ParseQuietHours(c.in)
		if (err != nil) != c.bad || (!c.bad && (from != c.from || to != c.to)) {
			t.Errorf("%q → %d %d %v", c.in, from, to, err)
		}
	}
}

func TestQuietHours(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	loc := b.cfg.Location
	b.cfg.QuietFrom, b.cfg.QuietTo = 23*60, 8*60
	ctx := context.Background()

	clock := time.Date(2026, 12, 14, 20, 0, 0, 0, loc)
	b.clock = func() time.Time { return clock }

	dayDL := time.Date(2026, 12, 15, 22, 0, 0, 0, loc).Unix()   // «остался 1 день» наступит ночью
	nightDL := time.Date(2026, 12, 15, 2, 50, 0, 0, loc).Unix() // «остался 1 час» наступит ночью
	f.events[1], f.events[2] = dayDL, nightDL
	b.checkDeadlines(ctx) // первый запуск: запоминаем молча
	take(out)

	// Ночь: новое задание откладывается, срочное напоминание приходит, обычное — нет.
	clock = time.Date(2026, 12, 15, 2, 0, 0, 0, loc)
	f.mu.Lock()
	f.events[3] = time.Date(2026, 12, 20, 23, 59, 0, 0, loc).Unix()
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	var night []sent
	for _, m := range take(out) {
		if m.chat == groupID { // владельцу при скачке часов приходит «я снова на связи» — тут не важно
			night = append(night, m)
		}
	}
	if len(night) != 1 || !strings.Contains(night[0].text, "Остался 1 час") || strings.Contains(night[0].text, "Остался 1 день") {
		t.Fatalf("ночью должно прийти только срочное напоминание: %+v", night)
	}
	var queued int
	b.store.View(func(s *storage.State) { queued = len(s.Queued) })
	if queued != 1 {
		t.Fatalf("новое задание должно ждать утра, в очереди %d", queued)
	}

	// Утро: отложенное и обычное напоминание уходят в группу.
	clock = time.Date(2026, 12, 15, 8, 30, 0, 0, loc)
	b.checkDeadlines(ctx)
	morning := take(out)
	var gotQueued, gotReminder bool
	for _, m := range morning {
		if m.chat != groupID {
			continue
		}
		if strings.Contains(m.text, "Отложено с ночи, написано в 02:00") && strings.Contains(m.text, "Новое задание") && m.kb != nil {
			gotQueued = true
		}
		if strings.Contains(m.text, "Остался 1 день") {
			gotReminder = true
		}
	}
	if !gotQueued || !gotReminder {
		t.Fatalf("утром: отложенное=%v напоминание=%v; %+v", gotQueued, gotReminder, morning)
	}
	b.store.View(func(s *storage.State) { queued = len(s.Queued) })
	if queued != 0 {
		t.Fatal("очередь должна опустеть")
	}
}

func TestPinnedDeadlines(t *testing.T) {
	ft := &fakeTelegram{failing: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(ft.handler))
	defer srv.Close()
	api, err := tgbotapi.NewBotAPIWithClient("TOKEN", srv.URL+"/bot%s/%s", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Europe/Moscow")
	store, _ := storage.Open(filepath.Join(t.TempDir(), "state.json"))
	future := time.Now().Add(72 * time.Hour).Unix()
	store.Update(func(s *storage.State) {
		s.Deadlines = map[string]*storage.Deadline{
			"1": {ID: 1, Name: "Практика 3", Course: "Физика", URL: "https://sdo/mod/assign/view.php?id=1", Time: future, Sent: map[string]bool{}},
		}
	})
	b := &Bot{cfg: &config.Config{AdminID: 111, GroupChatID: -5, Location: loc, SDOURL: "https://sdo"}, api: api, store: store}
	ctx := context.Background()
	count := func(method string) int {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		n := 0
		for _, p := range ft.path {
			if p == method {
				n++
			}
		}
		return n
	}

	b.updatePinned(ctx)
	send := ft.last("sendMessage")
	if send == nil || send.Get("chat_id") != "-5" || !strings.Contains(send.Get("text"), "Практика 3") || send.Get("disable_notification") != "true" {
		t.Fatalf("список не отправлен: %v", send)
	}
	pin := ft.last("pinChatMessage")
	if pin == nil || pin.Get("message_id") == "" || pin.Get("disable_notification") != "true" {
		t.Fatalf("не закреплено: %v", pin)
	}
	var id int
	b.store.View(func(s *storage.State) { id = s.PinnedID })

	// Ничего не изменилось — Telegram не трогаем.
	n := len(ft.path)
	b.updatePinned(ctx)
	if len(ft.path) != n {
		t.Fatal("без изменений сообщение не надо править")
	}

	// Новый дедлайн — правим то же сообщение.
	store.Update(func(s *storage.State) {
		s.Deadlines["2"] = &storage.Deadline{ID: 2, Name: "Тест 1", Course: "Матан", Time: future + 3600, Sent: map[string]bool{}}
	})
	b.updatePinned(ctx)
	edit := ft.last("editMessageText")
	if edit == nil || !strings.Contains(edit.Get("text"), "Тест 1") || edit.Get("message_id") == "" {
		t.Fatalf("закреп не обновлён: %v", edit)
	}
	if count("sendMessage") != 1 {
		t.Fatal("при обновлении не должно быть нового сообщения")
	}

	// Сообщение удалили — создаём новое, а старое открепляем; без права закреплять — одно предупреждение владельцу.
	ft.mu.Lock()
	ft.failing["editMessageText"] = "Bad Request: message to edit not found"
	ft.failing["pinChatMessage"] = "Bad Request: not enough rights to manage pinned messages in the chat"
	ft.mu.Unlock()
	store.Update(func(s *storage.State) { delete(s.Deadlines, "2") })
	b.updatePinned(ctx)
	var newID int
	var warned bool
	b.store.View(func(s *storage.State) { newID, warned = s.PinnedID, s.PinWarned })
	if newID == id || count("unpinChatMessage") != 1 || !warned {
		t.Fatalf("новое сообщение: id %d→%d, unpin=%d, warned=%v", id, newID, count("unpinChatMessage"), warned)
	}
	var adminMsgs int
	for _, p := range ft.reqs {
		if p.Get("chat_id") == "111" && strings.Contains(p.Get("text"), "Закреплять сообщения") {
			adminMsgs++
		}
	}
	if adminMsgs != 1 {
		t.Fatalf("владельца надо предупредить один раз, было %d", adminMsgs)
	}
}

func TestDayChanges(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Moscow")
	l := func(uid, sum, start, room string) storage.Lesson {
		return storage.Lesson{UID: uid, Category: "ЛК", Summary: sum, Start: "20261215T" + start + "00", End: "20261215T" + start + "00", Location: room, Teacher: "Иванов Иван Иванович"}
	}
	old := map[string]storage.Lesson{
		"a": l("a", "Матанализ", "0900", "А-1"),
		"b": l("b", "Физика", "1040", "Б-2"),
		"c": l("c", "Информатика", "1240", "В-3"),
		"x": l("x", "Прошедшая", "0700", "Г-4"),
	}
	cur := map[string]storage.Lesson{
		"a":  l("a", "Матанализ", "0900", "А-100"),
		"c2": l("c2", "Информатика", "1420", "В-3"),
		"d":  l("d", "Химия", "1620", "Д-5"),
	}
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, loc)
	after := time.Date(2026, 12, 15, 8, 0, 0, 0, loc) // пара в 07:00 уже прошла — про неё молчим
	got := strings.Join(dayChanges(old, cur, day, after, loc), "\n")
	for _, want := range []string{
		"аудитория: А-1 → <b>А-100</b>",
		"время: 12:40 → <b>14:20</b>",
		"Отменена:</b> 2 пара · 10:40 · 📖 Физика",
		"Новая пара:</b> 5 пара · 16:20 · 📖 Химия",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("нет %q в:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Прошедшая") {
		t.Errorf("прошедшую пару упоминать не надо:\n%s", got)
	}
}
