package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

// dueID — как due, но с настоящим ID: по нему дедлайн и закрывают.
func (t *filesTest) dueID(id int64, course, name, at string) {
	t.Helper()
	key := fmt.Sprint(id)
	t.due(key, course, name, at)
	t.b.store.Update(func(s *storage.State) { s.Deadlines[key].ID = id })
}

func (t *filesTest) closed(who int64, key string) (found, closed bool) {
	_, r := t.c.do(who, "GET", "/api/state", "")
	for _, x := range r["deadlines"].([]any) {
		if d := x.(map[string]any); d["key"] == key {
			return true, d["closed"] == true
		}
	}
	return false, false
}

func TestCloseStopsReminders(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	t.at("2026-12-20 12:00")
	t.dueID(101, "Физика", "Тест", "2026-12-24 12:00")
	t.dueID(102, "АиСД", "Лаба", "2026-12-24 12:00")
	run := func(at string) string { t.at(at); t.take(); t.b.sendReminders(ctx); return t.take() }
	for _, id := range []int64{10, 11} {
		t.post(id, "notify", `{"on":true}`, 200)
	}
	t.post(11, "deadlines/close", `{"key":"101","closed":true}`, 200)

	if _, closed := t.closed(11, "101"); !closed {
		t.Error("не закрылся у того, кто закрыл")
	}
	if found, closed := t.closed(10, "101"); !found || closed {
		t.Error("закрылся у другого")
	}

	// Остальным напоминание приходит целиком, закрывшему — только о втором.
	t.at("2026-12-23 12:30")
	t.take()
	t.b.sendReminders(ctx)
	got := map[int64]bool{}
	for _, call := range t.calls {
		for _, id := range []int64{10, 11} {
			got[id] = got[id] || strings.HasPrefix(call, fmt.Sprintf("sendMessage|%d|", id))
		}
		switch {
		case strings.HasPrefix(call, "sendMessage|11|"):
			if strings.Contains(call, "Тест") || !strings.Contains(call, "Лаба") || !strings.Contains(call, `"c:d:102"`) {
				t.Errorf("закрывшему: %s", call)
			}
		case strings.HasPrefix(call, "sendMessage|10|"):
			if !strings.Contains(call, "Тест") || !strings.Contains(call, `"c:l:0"`) {
				t.Errorf("другому: %s", call)
			}
		}
	}
	if !got[10] || !got[11] {
		t.Errorf("напоминания не пришли: %v", got)
	}

	// Вернул — прошедшая отметка не приходит, следующая приходит.
	t.post(11, "deadlines/close", `{"key":"101","closed":false}`, 200)
	if got := run("2026-12-23 12:40"); got != "" {
		t.Errorf("старое после возврата: %s", got)
	}
	t.post(11, "deadlines/close", `{"key":"101","closed":true}`, 200)

	// Перенесли — остаётся закрытым.
	t.dueID(101, "Физика", "Тест", "2026-12-28 12:00")
	if got := run("2026-12-27 12:30"); strings.Contains(got, "sendMessage|11|") || !strings.Contains(got, "sendMessage|10|") {
		t.Errorf("после переноса: %s", got)
	}

	// СДО ненадолго потеряла дедлайн: до срока помним, потом забываем.
	t.b.store.Update(func(s *storage.State) { delete(s.Deadlines, "101") })
	run("2026-12-27 13:00")
	if len(t.b.closedOf(11)) != 1 {
		t.Error("забыл раньше срока")
	}
	run("2026-12-28 13:00")
	t.b.store.View(func(s *storage.State) {
		if len(s.Closed) != 0 {
			t.Errorf("не забыл прошедшее: %v", s.Closed)
		}
	})
}

func TestCloseRights(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-20 12:00")
	t.dueID(101, "Физика", "Тест", "2026-12-24 12:00")
	t.dueID(102, "Физика", "Старый", "2026-12-19 12:00")
	d, err := t.b.saveManual(t.b.now().Add(48*time.Hour), "", "секрет", &tgbotapi.User{ID: 11}, false)
	if err != nil {
		t.Fatal(err)
	}
	mine := fmt.Sprint(d.ID)

	t.post(12, "deadlines/close", `{"key":"101","closed":true}`, 403)                  // не в группе
	t.post(10, "deadlines/close", `{"key":"`+mine+`","closed":true}`, 404)             // чужой личный
	t.post(11, "deadlines/close", `{"key":"102","closed":true}`, 404)                  // прошёл
	t.post(11, "deadlines/close", `{"key":"999","closed":true}`, 404)                  // нет такого
	t.post(11, "deadlines/close", `{"key":"-9223372036854775808","closed":true}`, 404) // край диапазона
	t.post(11, "deadlines/close", `{"key":"абв","closed":true}`, 400)
	t.b.store.View(func(s *storage.State) {
		if len(s.Closed) != 0 {
			t.Errorf("записалось лишнее: %v", s.Closed)
		}
	})

	// Свой личный закрывается, и напоминаний о нём нет.
	t.post(11, "deadlines/close", `{"key":"`+mine+`","closed":true}`, 200)
	t.at("2026-12-22 11:30")
	t.take()
	t.b.sendReminders(context.Background())
	if got := t.take(); strings.Contains(got, "секрет") {
		t.Errorf("напомнил о закрытом личном: %s", got)
	}
	// Вышел из группы: личные напоминания ещё идут, значит, и закрыть их можно.
	t.b.members.until = nil
	t.status["11"] = "left"
	t.post(11, "deadlines/close", `{"key":"`+mine+`","closed":false}`, 200)
}

func TestCloseButtons(tt *testing.T) {
	t := newFilesTest(tt)
	// /deadlines смотрит на настоящее время.
	at := time.Now().Add(72 * time.Hour).In(t.b.cfg.Location).Format("2006-01-02 15:04")
	for i := range 10 {
		t.dueID(int64(101+i), "Физика", fmt.Sprintf("Тест %02d", i), at)
	}
	t.want(t.msg(11, tgbotapi.Message{Text: "/deadlines"}), "Тест 00", `"c:l:0"`)
	t.want(t.press(11, "c:l:0"), "Страница 1 из 2", "▫️", "c:l:1")
	t.want(t.press(11, "c:l:99"), "Страница 2 из 2")
	t.want(t.press(11, "c:l:-5"), "Страница 1 из 2")
	t.want(t.press(11, "c:1:101:0"), "✅", "c:0:101:0")
	t.want(t.press(11, "c:d:102"), "закрыт у тебя", "c:o:102", "одни на всех")

	got := t.msg(11, tgbotapi.Message{Text: "/deadlines"})
	if t.want(got, "Тест 02", "Закрыто у тебя: 2"); strings.Contains(got, "Тест 00") || strings.Contains(got, "Тест 01") {
		t.Errorf("закрытое в списке: %s", got)
	}
	if got := t.msg(10, tgbotapi.Message{Text: "/deadlines"}); !strings.Contains(got, "Тест 00") || strings.Contains(got, "Закрыто") {
		t.Errorf("у другого: %s", got)
	}
	group := &tgbotapi.Chat{ID: groupID, Type: "supergroup"}
	if got := t.msg(11, tgbotapi.Message{Text: "/deadlines", Chat: group}); !strings.Contains(got, "Тест 00") || strings.Contains(got, "c:l") || strings.Contains(got, "Закрыто") {
		t.Errorf("в группе видно личное: %s", got)
	}
	t.want(t.press(11, "c:o:102"), "снова в твоём списке", "c:d:102")
	if n := len(t.b.closedOf(11)); n != 1 {
		t.Errorf("закрыто %d", n)
	}
	t.press(12, "c:d:101")
	if len(t.b.closedOf(12)) != 0 {
		t.Error("закрыл тот, кто не в группе")
	}
	for _, bad := range []string{"c:", "c:d", "c:d:x", "c:z:101", "c:l:99999999999999999999"} {
		t.press(11, bad)
	}
}
