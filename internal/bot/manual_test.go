package bot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestParseAdd(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Moscow")
	now := time.Date(2026, 12, 14, 16, 0, 0, 0, loc) // понедельник
	at := func(y, mo, d, h, mi int) time.Time { return time.Date(y, time.Month(mo), d, h, mi, 0, 0, loc) }
	ok := []struct {
		in           string
		when         time.Time
		course, name string
	}{
		{"25.12 Физика: реферат по оптике", at(2026, 12, 25, 23, 59), "Физика", "реферат по оптике"},
		{"25.12 18:00 реферат", at(2026, 12, 25, 18, 0), "", "реферат"},
		{"25.12.2026 9.30 Отчёт", at(2026, 12, 25, 9, 30), "", "Отчёт"},
		{"завтра 10:00 Отчёт по практике", at(2026, 12, 15, 10, 0), "", "Отчёт по практике"},
		{"пн ДЗ", at(2026, 12, 14, 23, 59), "", "ДЗ"},
		{"Пн 10:00 ДЗ", at(2026, 12, 21, 10, 0), "", "ДЗ"}, // сегодняшние 10:00 прошли — следующий понедельник
		{"вс Матан: ДЗ 5", at(2026, 12, 20, 23, 59), "Матан", "ДЗ 5"},
		{"пятницу Сдать: лабу", at(2026, 12, 18, 23, 59), "Сдать", "лабу"},
		{"10.01 Экзамен", at(2027, 1, 10, 23, 59), "", "Экзамен"}, // в декабре «10.01» — это январь
	}
	for _, c := range ok {
		when, course, name, err := parseAdd(c.in, now, loc)
		if err != nil || !when.Equal(c.when) || course != c.course || name != c.name {
			t.Errorf("%q → %v %q %q %v", c.in, when, course, name, err)
		}
	}
	for _, in := range []string{"", "14.12 10:00 прошло", "31.02 нет такой", "25.12", "25.12 18:00", "абв что-то", "25.12 25:00 x"} {
		if _, _, _, err := parseAdd(in, now, loc); err == nil {
			t.Errorf("%q: ожидалась ошибка", in)
		}
	}
}

func TestManualDeadlines(t *testing.T) {
	ft := &fakeTelegram{failing: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(ft.handler))
	defer srv.Close()
	api, err := tgbotapi.NewBotAPIWithClient("TOKEN", srv.URL+"/bot%s/%s", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, _ := newTestBot(t, f)
	b.api, b.out = api, nil
	b.cfg.Editors = []int64{555}
	ctx := context.Background()
	b.checkDeadlines(ctx) // первый запуск СДО

	msg := func(from int64, chat int64, text string) *tgbotapi.Message {
		cmd := strings.Fields(text)[0]
		return &tgbotapi.Message{MessageID: 1, From: &tgbotapi.User{ID: from, FirstName: "Аня"}, Text: text,
			Chat:     &tgbotapi.Chat{ID: chat, Type: map[bool]string{true: "private", false: "supergroup"}[chat > 0]},
			Entities: []tgbotapi.MessageEntity{{Type: "bot_command", Offset: 0, Length: len(cmd)}}}
	}
	sentTo := func(chat int64, substr string) bool {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		for i, p := range ft.path {
			if p == "sendMessage" && ft.reqs[i].Get("chat_id") == fmt.Sprint(chat) && strings.Contains(ft.reqs[i].Get("text"), substr) {
				return true
			}
		}
		return false
	}

	// Чужой не может добавить.
	b.handleMessage(ctx, msg(999, 999, "/add 25.12 Физика: реферат"))
	if !sentTo(999, "только владелец бота и редакторы") {
		t.Fatal("чужому должен прийти отказ")
	}

	// Редактор добавляет в личке: ответ ему и объявление в группе.
	day := time.Now().In(b.cfg.Location).AddDate(0, 0, 10).Format("02.01")
	b.handleMessage(ctx, msg(555, 555, "/add "+day+" Физика: реферат по оптике"))
	if !sentTo(555, "Добавил дедлайн №1") || !sentTo(groupID, "Новый дедлайн</b> (добавил(а) Аня)") {
		t.Fatal("нет ответа или объявления в группе")
	}
	var d *storage.Deadline
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if d == nil || d.Kind != manualKind || d.Course != "Физика" || d.ID != -1 {
		t.Fatalf("в состоянии: %+v", d)
	}

	// Проверка СДО не считает его «пропавшим» и не удаляет.
	b.checkDeadlines(ctx)
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if d == nil || sentTo(adminID, "Пропали из календаря") {
		t.Fatal("свой дедлайн не должен пропадать при проверке СДО")
	}
	if !strings.Contains(b.deadlinesText(), "реферат по оптике ✍️") {
		t.Fatalf("нет в /deadlines:\n%s", b.deadlinesText())
	}

	// Изменение: без времени остаётся прежнее, без названия — прежнее название; напоминания сбрасываются.
	b.store.Update(func(s *storage.State) { s.Deadlines["m1"].Sent["7d"] = true })
	next := time.Now().In(b.cfg.Location).AddDate(0, 0, 20)
	b.handleMessage(ctx, msg(999, 999, "/edit 1 "+next.Format("02.01")))
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if !d.Sent["7d"] {
		t.Fatal("чужой не должен менять")
	}
	b.handleMessage(ctx, msg(555, 555, "/edit 1 "+next.Format("02.01")))
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if got := time.Unix(d.Time, 0).In(b.cfg.Location).Format("02.01 15:04"); got != next.Format("02.01")+" 23:59" || d.Name != "реферат по оптике" || d.Course != "Физика" || d.Sent["7d"] {
		t.Fatalf("после переноса: %s %+v", got, d)
	}
	if !sentTo(groupID, "Дедлайн изменён") || !sentTo(555, "теперь такой") {
		t.Fatal("нет ответа или объявления об изменении")
	}
	b.handleMessage(ctx, msg(555, 555, "/edit 1 "+next.Format("02.01")+" 18:00 Химия: доклад"))
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if d.Name != "доклад" || d.Course != "Химия" || time.Unix(d.Time, 0).In(b.cfg.Location).Hour() != 18 {
		t.Fatalf("после переименования: %+v", d)
	}
	b.handleMessage(ctx, msg(555, 555, "/edit 77 "+next.Format("02.01")))
	if !sentTo(555, "дедлайна №77 нет") {
		t.Fatal("нет ошибки про чужой номер")
	}

	// Удаление кнопкой: чужому отказ, редактору — удаление.
	press := func(from int64) {
		b.handleCallback(ctx, &tgbotapi.CallbackQuery{ID: "cb", Data: "rm:1", From: &tgbotapi.User{ID: from, FirstName: "Аня"},
			Message: &tgbotapi.Message{MessageID: 7, Chat: &tgbotapi.Chat{ID: 555, Type: "private"}}})
	}
	press(999)
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if d == nil {
		t.Fatal("чужой не должен удалять")
	}
	press(555)
	b.store.View(func(s *storage.State) { d = s.Deadlines["m1"] })
	if d != nil || !sentTo(groupID, "Дедлайн отменён") {
		t.Fatal("дедлайн не удалён или группа не узнала об отмене")
	}
	if e := ft.last("editMessageText"); e == nil || !strings.Contains(e.Get("text"), "Дедлайн удалён") {
		t.Fatalf("сообщение с кнопкой не обновлено: %v", e)
	}
}

func TestCompactMassChanges(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	ctx := context.Background()
	b.checkDeadlines(ctx)
	take(out)

	base := time.Now().Add(20 * 24 * time.Hour).Unix()
	f.mu.Lock()
	for i := int64(1); i <= 7; i++ {
		f.events[i] = base + i*3600
	}
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	got := take(out)
	if len(got) != 1 || !strings.Contains(got[0].text, "Новые задания в СДО (7)") || !strings.Contains(got[0].text, "<b>Физика</b>: 7 заданий") {
		t.Fatalf("ожидалась сводка: %+v", got)
	}

	// Перенесли 4 срока — тоже сводкой; 2 — подробно, как раньше.
	f.mu.Lock()
	for i := int64(1); i <= 4; i++ {
		f.events[i] += 86400
	}
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	got = take(out)
	if len(got) != 1 || !strings.Contains(got[0].text, "Перенесены сроки (4)") || strings.Contains(got[0].text, "было:") {
		t.Fatalf("переносы сводкой: %+v", got)
	}
	f.mu.Lock()
	f.events[5] += 86400
	f.events[6] += 86400
	f.mu.Unlock()
	b.checkDeadlines(ctx)
	got = take(out)
	if len(got) != 1 || !strings.Contains(got[0].text, "Перенесён срок") || strings.Count(got[0].text, "было:") != 2 {
		t.Fatalf("два переноса — подробно: %+v", got)
	}
}
