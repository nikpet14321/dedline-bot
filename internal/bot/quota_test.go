package bot

import (
	"fmt"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestQuota(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-24 12:00")
	f := &fakeAI{reply: `{"date":"2026-12-25","name":"Реферат"}`}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	const ask, said = `{"text":"что завтра"}`, `{"text":"в пятницу реферат"}`
	left := func(id int64) string {
		t.Helper()
		_, r := t.c.do(id, "GET", "/api/state", "")
		return fmt.Sprint(r["askLeft"], "/", r["askLimit"], " ", r["saidLeft"], "/", r["saidLimit"])
	}
	expect := func(id int64, want string) {
		t.Helper()
		if got := left(id); got != want {
			t.Errorf("остаток у %d: %s вместо %s", id, got, want)
		}
	}
	expect(11, "10/10 10/10")
	expect(10, "30/30 30/30") // у старосты больше
	t.post(adminID, "settings", `{"limit":"editor","value":10}`, 200)

	// Ровно на пяти приходит одно сообщение, и только этому человеку.
	t.take()
	for i := range 10 {
		if r := t.post(11, "ask", ask, 200); r["left"] != float64(9-i) {
			t.Errorf("после вопроса %d: %v", i+1, r["left"])
		}
		got := t.take()
		if warned := strings.Contains(got, "sendMessage|11||⏳"); warned != (i == 4) || strings.Count(got, "⏳") > 1 {
			t.Errorf("вопрос %d: %s", i+1, got)
		}
	}
	expect(11, "0/10 10/10") // у дедлайнов счёт свой
	expect(10, "10/10 10/10")
	t.post(11, "ask", ask, 429)
	t.silent(t.take())

	// Дедлайны текстом: простая запись не тратится, неудачная тратится.
	if r := t.post(11, "deadlines/parse", `{"text":"завтра 10:00 физика: лаба 2"}`, 200); r["left"] != float64(10) {
		t.Errorf("простая запись: %v", r)
	}
	for range 4 {
		t.post(11, "deadlines/parse", said, 200)
	}
	f.reply = "не знаю"
	t.take()
	t.post(11, "deadlines/parse", said, 422)
	t.want(t.take(), "sendMessage|11||⏳", "ещё <b>5</b> дедлайнов", "/add")
	expect(11, "0/10 5/10")

	// Личка: остаток под ответом, предупреждение после него.
	private := func(id int64, text string) string {
		t.take()
		t.b.replyAsk(t.Context(), &tgbotapi.Message{From: &tgbotapi.User{ID: id}, Chat: &tgbotapi.Chat{ID: id, Type: "private"}}, text)
		return t.take()
	}
	t.want(private(10, "что завтра"), "Сегодня осталось вопросов к ИИ: 9 из 10.")
	t.b.store.Update(func(s *storage.State) { s.AIParsed["20261224|10|ask"] = 4 })
	got := private(10, "что завтра")
	t.want(got, "вопросов к ИИ: 5 из 10.", "⏳ На сегодня осталось <b>5</b> вопросов", "снова будет 10")
	if strings.Index(got, "🤖") > strings.Index(got, "⏳") {
		t.Errorf("предупреждение раньше ответа: %s", got)
	}
	t.want(t.msg(10, tgbotapi.Message{Text: "привет"}), "вопросов к ИИ: 5 из 10", "дедлайнов обычным текстом: 10 из 10")

	// Лимит 5 и меньше: сообщения нет. На группу осталось меньше, чем у человека: видно меньшее число.
	t.at("2026-12-25 12:00")
	expect(11, "10/10 10/10") // новый день
	t.post(adminID, "settings", `{"limit":"ask","value":5}`, 200)
	for range 5 {
		if got := private(11, "что завтра"); !strings.Contains(got, " из 5.") || strings.Contains(got, "⏳") {
			t.Errorf("лимит 5: %s", got)
		}
	}
	t.b.store.Update(func(s *storage.State) { s.AIParsed = map[string]int{"20261225|11|ask": 1, "20261225|10|support": 96} })
	expect(11, "3/5 3/10")
	t.b.store.Update(func(s *storage.State) { s.AIParsed = map[string]int{"20261225|11": 4, "20261225|10|support": 93} })
	t.take()
	t.post(11, "deadlines/parse", said, 422) // у человека осталось бы 5, но на группу только 2
	if got := t.take(); strings.Contains(got, "⏳") {
		t.Errorf("на группу меньше пяти: %s", got)
	}
}
