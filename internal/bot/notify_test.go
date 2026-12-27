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

func (t *filesTest) due(key, course, name, at string) {
	t.Helper()
	when, err := time.ParseInLocation("2006-01-02 15:04", at, t.b.cfg.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines[key] = &storage.Deadline{ID: 1, Name: name, Course: course, Kind: "due", Time: when.Unix(), Sent: map[string]bool{"7d": true, "3d": true, "1d": true, "3h": true, "1h": true}}
	})
}

func TestNotify(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.at("2026-12-20 12:00")
	t.due("1", "Физика (часть 2)", "Лаба", "2026-12-24 12:00")
	t.due("2", "АиСД", "Тест", "2026-12-24 13:00")
	t.due("3", "Физика", "Уже горит", "2026-12-20 14:00")
	run := func(at string) string { t.at(at); t.take(); t.b.sendReminders(ctx); return t.take() }

	if got := run("2026-12-20 12:05"); got != "" {
		t.Fatalf("никто не включал: %s", got)
	}
	t.post(12, "notify", `{"on":true}`, 403)
	t.post(11, "notify", `{"mark":"9d","set":true}`, 400)
	t.post(11, "notify", `{"subject":"Химия","set":true}`, 400)
	r := t.post(11, "notify", `{"on":true}`, 200)
	if r["on"] != true || r["all"] != true || r["noDM"] != false {
		t.Errorf("включил: %v", r)
	}
	if got := run("2026-12-20 12:10"); got != "" { // наступившее до включения не догоняет
		t.Errorf("сразу после включения: %s", got)
	}

	// Последнюю отметку убрать нельзя.
	t.post(11, "notify", `{"mark":"1d","set":false}`, 200)
	t.post(11, "notify", `{"mark":"3h","set":false}`, 400)
	t.post(11, "notify", `{"mark":"3d","set":true}`, 200)

	// Только физика: название в СДО немного другое.
	t.post(11, "notify", `{"subject":"Физика","set":true}`, 200)
	got := run("2026-12-21 12:30")
	if t.want(got, "sendMessage|11|", "Лаба", "Осталось 3 дня"); strings.Contains(got, "Тест") || strings.Contains(got, fmt.Sprintf("sendMessage|%d", groupID)) {
		t.Errorf("лишнее: %s", got)
	}
	if got := run("2026-12-22 12:30") + run("2026-12-23 13:00"); got != "" { // отметку «день» выключили
		t.Errorf("повтор: %s", got)
	}

	// Перенесли — напоминаем заново. Ночью обычное ждёт утра, срочное приходит.
	t.due("1", "Физика (часть 2)", "Лаба", "2026-12-27 02:00")
	if got := run("2026-12-24 02:30"); got != "" {
		t.Errorf("ночью: %s", got)
	}
	// Смена настроек не теряет то, что ждёт утра.
	t.post(11, "notify", `{"mark":"1h","set":true}`, 200)
	t.want(run("2026-12-24 08:10"), "sendMessage|11|", "Лаба")
	t.want(run("2026-12-26 23:30"), "sendMessage|11|", "Осталось 3 часа")
	t.b.store.View(func(s *storage.State) {
		if n := s.Notify[11]; len(n.Sent) != 1 {
			t.Errorf("не забыл старое: %v", n.Sent)
		}
	})

	// Вышел из группы — выключаем.
	t.due("4", "Физика", "Доклад", "2026-12-28 12:00")
	t.b.members.until = nil
	t.status["11"] = "left"
	if got := run("2026-12-27 12:00"); strings.Contains(got, "sendMessage") || t.b.notifyOf(11).On {
		t.Errorf("вышел: %s", got)
	}
}

func TestNotifyButtons(tt *testing.T) {
	t := newFilesTest(tt)
	t.want(t.msg(12, tgbotapi.Message{Text: "/notify"}), notMember)
	t.want(t.msg(11, tgbotapi.Message{Text: "/notify"}), "Сейчас напоминания о дедлайнах выключены", "n:on")
	t.want(t.press(11, "n:on"), "За сколько: <b>1 день, 3 часа</b>", "Предметы: <b>все</b>")
	t.press(11, "n:m:1d")
	t.want(t.press(11, "n:m:3h"), "answerCallbackQuery")
	if n := t.b.notifyOf(11); !n.On || n.Marks["1d"] || !n.Marks["3h"] {
		t.Errorf("отметки: %+v", n)
	}
	t.want(t.press(11, "n:s"), "✅ Все предметы", "Физика", noSubject)
	t.press(11, "n:x:"+subjectHash("Физика"))
	if n := t.b.notifyOf(11); !n.Some || len(n.Subjects) != 1 || !wantsSubject(n, "Физика (часть 2)") || wantsSubject(n, "АиСД") || wantsSubject(n, "") {
		t.Errorf("предметы: %+v", n)
	}
	t.press(11, "n:x:"+subjectHash("Физика"))
	t.want(t.press(11, "n:home"), "напоминаний не будет")
	t.press(11, "n:x:"+subjectHash(noCourse))
	if n := t.b.notifyOf(11); !wantsSubject(n, "") {
		t.Errorf("без предмета: %+v", n)
	}
	t.press(11, "n:off")
	if t.b.notifyOf(11).On || t.b.notifyOf(10).On {
		t.Error("не выключилось")
	}
	for _, s := range t.b.notifySubjects(t.b.notifyOf(11)) {
		if len("n:x:"+subjectHash(s)) > 64 {
			t.Error("длинная кнопка", s)
		}
	}
}
