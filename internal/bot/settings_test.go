package bot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"dedline-bot/internal/storage"
)

func (t *filesTest) remindGroup(at string) string {
	t.Helper()
	t.at(at)
	t.take()
	t.b.sendReminders(context.Background())
	return t.take()
}

func (t *filesTest) silent(got string) {
	t.Helper()
	if got != "" {
		t.Errorf("не должно было прийти: %s", got)
	}
}

func TestGroupMarks(tt *testing.T) {
	t := newFilesTest(tt)
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	add := func(key, name, at string) {
		t.due(key, "Физика", name, at)
		t.b.store.Update(func(s *storage.State) { s.Deadlines[key].Sent = map[string]bool{} })
	}
	t.at("2026-12-01 12:00")
	add("1", "Лаба", "2026-12-21 12:00")

	// Обычный набор: 14 дней, 2 дня и 12 часов сначала выключены.
	if got := t.b.remindWhen(); got != "за 7 дней, 3 дня, 1 день, 3 часа и 1 час" {
		t.Errorf("обычные отметки: %s", got)
	}
	t.silent(t.remindGroup("2026-12-07 12:05"))
	t.post(adminID, "settings", `{"mark":"14d","set":true}`, 200) // уже наступила: старое не догоняет
	t.silent(t.remindGroup("2026-12-07 12:15"))

	// Каждая отметка отдельно.
	t.post(adminID, "settings", `{"mark":"7d","set":false}`, 200)
	t.silent(t.remindGroup("2026-12-14 12:05"))
	t.post(adminID, "settings", `{"mark":"7d","set":true}`, 200)
	t.silent(t.remindGroup("2026-12-14 12:15"))
	t.want(t.remindGroup("2026-12-18 12:05"), fmt.Sprintf("sendMessage|%d", groupID), "Осталось 3 дня", "Лаба")
	t.silent(t.remindGroup("2026-12-18 12:15"))
	t.post(adminID, "settings", `{"mark":"2d","set":true}`, 200)
	t.want(t.remindGroup("2026-12-19 12:05"), "Осталось 2 дня")
	add("2", "Тест", "2027-01-04 12:00")
	t.want(t.remindGroup("2026-12-21 12:05"), "Осталось 2 недели", "Тест")

	// Ночью срочное приходит, пока владелец не запретил; запрещённое ждёт утра.
	add("3", "Ночное", "2026-12-24 09:30")
	t.want(t.remindGroup("2026-12-23 12:00"), "Остался 1 день", "Ночное")
	t.want(t.remindGroup("2026-12-24 06:35"), "Осталось 3 часа")
	add("4", "Утреннее", "2026-12-25 09:30")
	t.remindGroup("2026-12-24 12:00")
	t.post(adminID, "settings", `{"night":false}`, 200)
	t.silent(t.remindGroup("2026-12-25 06:35"))
	t.want(t.remindGroup("2026-12-25 08:05"), "Осталось 3 часа", "Утреннее")
	if t.b.nightMarks() != "" {
		t.Errorf("ночью: %q", t.b.nightMarks())
	}

	// Последнюю убрать нельзя, чужих отметок нет.
	for _, k := range []string{"14d", "7d", "3d", "2d", "1d", "3h"} {
		t.post(adminID, "settings", `{"mark":"`+k+`","set":false}`, 200)
	}
	t.want(fmt.Sprint(t.post(adminID, "settings", `{"mark":"1h","set":false}`, 400)), "хотя бы одну")
	t.post(adminID, "settings", `{"mark":"9d","set":true}`, 400)
	if got := t.b.remindWhen(); got != "за 1 час" {
		t.Errorf("осталась одна: %s", got)
	}

	// Личные дедлайны и выбор людей от этого не зависят.
	t.at("2026-12-20 12:00")
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines = map[string]*storage.Deadline{}
		s.Personal["m1"] = &storage.Deadline{ID: -1, Name: "личный", Kind: personalKind, OwnerID: 11, Time: t.b.now().AddDate(0, 0, 3).Unix(), Sent: map[string]bool{}}
	})
	t.want(t.remindGroup("2026-12-20 12:05"), "sendMessage|11|", "Осталось 3 дня")
	if got := fmt.Sprint(markTitles(reminders)); got != "[7 дней 3 дня 1 день 3 часа 1 час]" { // номера записаны в Notify.Sent
		t.Errorf("порядок личных отметок: %s", got)
	}
}

func TestExamSettings(tt *testing.T) {
	t := newFilesTest(tt)
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.b.store.Update(func(s *storage.State) {
		s.Lessons["e"] = storage.Lesson{UID: "e", Category: "Э", Summary: "Э Физика", Start: "20270120T090000", End: "20270120T103000"}
	})
	run := func(at string) string { t.at(at); t.take(); t.b.remindExams(context.Background()); return t.take() }

	t.silent(run("2027-01-06 12:00")) // 14 дней выключены
	t.post(adminID, "settings", `{"examMark":14,"set":true}`, 200)
	t.silent(run("2027-01-06 13:00")) // и старое не догоняет
	t.post(adminID, "settings", `{"examHour":12}`, 200)
	t.silent(run("2027-01-13 11:50"))
	t.want(run("2027-01-13 12:05"), "через 7 дней", "Физика")
	t.post(adminID, "settings", `{"examMark":3,"set":false}`, 200)
	t.silent(run("2027-01-17 12:05"))
	t.post(adminID, "settings", `{"examMark":2,"set":true}`, 200)
	t.want(run("2027-01-18 12:05"), "Физика")
	t.silent(run("2027-01-18 13:05"))

	// Выбранный час попал на тихие часы: пишем, как только они закончатся.
	t.post(adminID, "settings", `{"quiet":"10:00-08:00"}`, 200)
	t.want(run("2027-01-19 08:10"), "завтра")

	if got := t.b.examWhen(); got != "за 14 дней, 7 дней, 2 дня и накануне" {
		t.Errorf("отметки: %s", got)
	}
	for _, d := range []string{"14", "7", "2"} {
		t.post(adminID, "settings", `{"examMark":`+d+`,"set":false}`, 200)
	}
	t.post(adminID, "settings", `{"examMark":1,"set":false}`, 400)
	t.post(adminID, "settings", `{"examMark":5,"set":true}`, 400)
	t.post(adminID, "settings", `{"examHour":3}`, 400)
	if got := t.b.examWhen(); got != "накануне" {
		t.Errorf("одна отметка: %s", got)
	}
}

func TestOwnerSettings(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	t.at("2026-12-24 12:00")

	// Выключенное владельцу не приходит, но остаётся в ленте.
	t.post(adminID, "settings", `{"kinds":{"my_grades":false,"manual":false}}`, 200)
	t.take()
	t.b.noticeOwner(ctx, tellGrades, "оценка пять", nil)
	t.silent(t.take())
	t.b.noticeOwner(ctx, tellCourses, "курс", nil)
	t.want(t.take(), fmt.Sprintf("sendMessage|%d|", adminID), "курс")
	_, feed := t.c.do(adminID, "GET", "/api/feed", "")
	t.want(fmt.Sprint(feed), "оценка пять")
	if _, feed = t.c.do(11, "GET", "/api/feed", ""); strings.Contains(fmt.Sprint(feed), "оценка") {
		t.Error("оценки владельца видны другим")
	}
	// Что выключил себе владелец, другим знать незачем.
	if _, st := t.c.do(11, "GET", "/api/state", ""); fmt.Sprint(st["muted"]) != "[manual]" {
		t.Errorf("приложению: %v", st["muted"])
	}

	// Дедлайн от старосты добавляется без сообщения в группу.
	t.post(10, "deadlines", `{"date":"2026-12-30","name":"Реферат","course":"Физика","shared":true}`, 200)
	if got := t.take(); strings.Contains(got, "Новый дедлайн") {
		t.Errorf("в группу: %s", got)
	}
	if len(t.b.futureDeadlines()) != 1 {
		t.Error("дедлайн не добавился")
	}

	// Изменения расписания: на сколько дней вперёд.
	cur := map[string]storage.Lesson{"n": {UID: "n", Summary: "ЛК Физика", Start: "20261227T090000", End: "20261227T103000"}}
	if text, _ := t.b.scheduleGroupNotice(nil, cur); text != "" {
		t.Errorf("слишком рано: %s", text)
	}
	t.post(adminID, "settings", `{"scheduleDays":7}`, 200)
	text, kb := t.b.scheduleGroupNotice(nil, cur)
	if t.want(text, "Воскресенье, 27 декабря:", "Новая пара"); len(kb.InlineKeyboard) != 1 {
		t.Errorf("кнопки: %v", kb)
	}
	t.post(adminID, "settings", `{"scheduleDays":100000}`, 400)

	// ИИ: лимиты и выключатель.
	f := &fakeAI{reply: "в пятницу"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	t.post(adminID, "settings", `{"limit":"ask","value":3}`, 200)
	for range 3 {
		t.post(11, "ask", `{"text":"что завтра"}`, 200)
	}
	t.want(fmt.Sprint(t.post(11, "ask", `{"text":"что завтра"}`, 429)), "до 3 вопросов")
	t.post(adminID, "settings", `{"limit":"group","value":3}`, 200)
	t.want(fmt.Sprint(t.post(10, "ask", `{"text":"что завтра"}`, 429)), "на всю группу")
	for _, body := range []string{`{"limit":"ask","value":0}`, `{"limit":"ask","value":-5}`, `{"limit":"ask","value":201}`, `{"limit":"group","value":2001}`, `{"limit":"x","value":5}`} {
		t.post(adminID, "settings", body, 400)
	}
	r := t.post(adminID, "settings", `{"limit":"ask","value":7}`, 200)
	t.want(fmt.Sprint(r["ai"]), "options:[3 5 7 10 20 50] value:7")
	if len(userLimits) != 5 || slices.Contains(userLimits, 7) {
		t.Error("общий список вариантов испортился")
	}
	t.post(adminID, "settings", `{"ai":false}`, 200)
	calls := f.calls
	if t.post(11, "ask", `{"text":"что завтра"}`, 409); f.calls != calls || t.b.aiOn() {
		t.Error("ИИ не выключился")
	}

	// Старосте и участникам настройки закрыты.
	for _, id := range []int64{10, 11, 999} {
		for _, body := range []string{`{"mark":"1h","set":false}`, `{"ai":true}`, `{"limit":"group","value":2000}`, `{"kinds":{"my_grades":true}}`} {
			t.post(id, "settings", body, 403)
		}
	}

	// Перезапуск помнит, сброс возвращает обычное.
	b := &Bot{cfg: t.b.cfg, store: t.b.store}
	if b.loadSettings(); b.askLimit() != 7 || b.scheduleDays() != 7 || !b.muted(tellGrades) {
		t.Error("забыл после перезапуска")
	}
	if r := t.post(adminID, "settings", `{"reset":true}`, 200); r["changed"] != false || !t.b.aiOn() || t.b.askLimit() != maxAskedPerDay || t.b.aiLimit() != 100 || t.b.muted(tellGrades) {
		t.Errorf("сброс: %v", r)
	}
	// Включил и выключил обратно — ничего не поменялось.
	t.post(adminID, "settings", `{"mark":"12h","set":true}`, 200)
	if r := t.post(adminID, "settings", `{"mark":"12h","set":false}`, 200); r["changed"] != false {
		t.Errorf("считает изменённым: %v", t.b.prefs())
	}
}

// Справка для людей и для ИИ говорит то, что стоит в настройках.
func TestSettingsInHelp(tt *testing.T) {
	t := newFilesTest(tt)
	t.want(t.b.helpText(false), "напоминания о дедлайнах за 7 дней, 3 дня, 1 день, 3 часа и 1 час.", "напоминает в чате группы за 7 дней, 3 дня и накануне.")
	t.post(adminID, "settings", `{"kinds":{"exams":false,"new":false}}`, 200)
	t.post(adminID, "settings", `{"mark":"12h","set":true}`, 200)
	got := t.b.aiKnowledge()
	if t.want(got, "приходят переносы сроков и напоминания", "12 часов"); strings.Contains(got, "новые задания,") || strings.Contains(got, "О зачётах и экзаменах") {
		t.Errorf("справка: %s", got)
	}
}
