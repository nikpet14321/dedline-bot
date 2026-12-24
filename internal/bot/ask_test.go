package bot

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestIsQuestion(t *testing.T) {
	for text, want := range map[string]bool{
		"Когда следующая физика?": true, "что сдать на этой неделе": true, "какие завтра пары": true, "завтра какие пары": true,
		"во сколько завтра начало": true, "в какой аудитории в пятницу физика": true, "есть ли в среду окна": true, "физика следующая когда": true,
		"в пятницу экзамен?": true, "покажи дедлайны на неделю": true, "что у нас завтра": true, "а в четверг что сдавать?": true,
		"в пятницу сдать реферат по физике": false, "завтра эссе «Что делать?»": false, "до 25.12 лаба 3": false, "привет": false,
		"что-то сдать завтра": false, "25 декабря доклад о том, как устроен лазер": false,
	} {
		if isQuestion(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func TestAsk(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-24 12:00") // четверг
	f := &fakeAI{reply: "**Физика** в <пятницу>"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	t.b.store.Update(func(s *storage.State) {
		s.Lessons = map[string]storage.Lesson{}
		for uid, l := range map[string][4]string{
			"a": {"ЛК", "ЛК Алгебра", "20261224T090000", "20261224T103000"},
			"b": {"ПР", "ПР Алгебра", "20261224T142000", "20261224T155000"},
			"c": {"ЛК", "ЛК Физика", "20270301T090000", "20270301T103000"}, // дальше трёх недель
			"d": {"Э", "Э Алгебра", "20270120T090000", "20270120T103000"},
		} {
			s.Lessons[uid] = storage.Lesson{UID: uid, Category: l[0], Summary: l[1], Start: l[2], End: l[3], Location: "А-1"}
		}
		s.Lessons["e"] = storage.Lesson{UID: "e", Category: "ЛК", Summary: "ЛК Алгебра", Start: "20261224T104000", End: "20261224T121000"}
		s.Personal["m1"] = &storage.Deadline{ID: -1, Name: "секрет", Kind: personalKind, OwnerID: 11, Time: t.b.now().Add(time.Hour).Unix()}
	})
	t.due("1", "Физика", "Лаба\n3", "2026-12-25 23:59")
	t.due("2", "Физика", "Отчёт", "2026-12-29 18:00")

	r := t.post(11, "ask", `{"text":"Когда следующая физика?"}`, 200)
	if r["answer"] != "Физика в <пятницу>" || !strings.Contains(fmt.Sprint(r["note"]), "личные дедлайны он не видит") {
		t.Errorf("ответ: %v", r)
	}
	sent := fmt.Sprint(f.got)
	t.want(sent, "Сейчас четверг, 24 декабря 2026 года, 12:00", "четверг, 24 декабря (сегодня)", "Алгебра, лекция", "(уже закончилась)", "окно 12:10–14:20",
		"пятница, 25 декабря (завтра): пар нет", "Следующая неделя:", "- понедельник, 1 марта, 1 пара, 09:00–10:30 Физика", "Алгебра, экзамен",
		"пятница, 25 декабря (завтра), до 23:59: Физика — Лаба 3 (срок сдачи)", "Когда следующая физика?")
	for _, bad := range []string{"секрет", "Аня", webToken} {
		if strings.Contains(sent, bad) {
			t.Errorf("ушло лишнее: %s", bad)
		}
	}
	if r := t.post(10, "ask", `{"text":"что завтра"}`, 200); strings.Contains(fmt.Sprint(r["note"]), "личные") {
		t.Errorf("у него личных нет: %v", r)
	}

	// До ИИ не доходит.
	calls := f.calls
	t.post(12, "ask", `{"text":"что завтра"}`, 403)
	t.post(11, "ask", `{"text":" ?"}`, 400)
	t.post(11, "ask", `{"text":"что `+strings.Repeat("a1", 20)+`"}`, 400)
	t.post(11, "ask", `{"text":"`+strings.Repeat("что ", 200)+`"}`, 400)
	if f.calls != calls {
		t.Error("лишний запрос к ИИ")
	}

	f.err = errors.New("нет связи")
	t.post(11, "ask", `{"text":"что завтра"}`, 409)
	f.err = nil
	t.b.store.Update(func(s *storage.State) { s.AIParsed = map[string]int{} })
	f.reply = `{"date":"2026-12-25","name":"Реферат"}`
	for range maxAskedPerDay {
		t.post(11, "ask", `{"text":"что завтра"}`, 200)
	}
	t.want(fmt.Sprint(t.post(11, "ask", `{"text":"что завтра"}`, 429)), "до 10 вопросов")
	t.post(10, "ask", `{"text":"что завтра"}`, 200) // у другого человека счёт свой
	for range maxParsedPerDay {                     // и у дедлайнов тоже
		t.post(11, "deadlines/parse", `{"text":"в пятницу реферат"}`, 200)
	}
	t.want(fmt.Sprint(t.post(11, "deadlines/parse", `{"text":"в пятницу реферат"}`, 429)), "до 10 дедлайнов")
	t.at("2026-12-25 00:01")
	t.post(11, "ask", `{"text":"что завтра"}`, 200) // новый день
	t.b.cfg.AIDailyLimit = 1
	t.want(fmt.Sprint(t.post(10, "ask", `{"text":"что завтра"}`, 429)), "на всю группу")
	t.b.cfg.AIDailyLimit = 100
	f.reply = "Физика в <пятницу>"

	// Личка.
	t.take()
	t.b.replyAsk(t.Context(), &tgbotapi.Message{From: &tgbotapi.User{ID: 11}, Chat: &tgbotapi.Chat{ID: 11, Type: "private"}}, "что завтра")
	t.want(t.take(), "sendMessage|11|", "🤖 Физика в &lt;пятницу&gt;")
	t.want(t.msg(11, tgbotapi.Message{Text: "привет"}), "что и когда сдать", "Ещё можно спросить")
	t.b.ai = nil
	t.post(11, "ask", `{"text":"что завтра"}`, 409)
	if got := t.msg(11, tgbotapi.Message{Text: "когда физика"}); got != "" {
		t.Errorf("без ИИ: %s", got)
	}
}

func TestWeekLoad(tt *testing.T) {
	t := newFilesTest(tt)
	mon := time.Date(2026, 12, 21, 0, 0, 0, 0, t.b.cfg.Location)
	lessons := map[string]storage.Lesson{}
	for i, h := range []string{"0900 1030", "1040 1210", "1420 1550", "1620 1750"} {
		from, to, _ := strings.Cut(h, " ")
		lessons[h] = storage.Lesson{UID: h, Category: "ЛК", Summary: fmt.Sprintf("ЛК Предмет %d", i), Start: "20261222T" + from + "00", End: "20261222T" + to + "00"}
	}
	ds := []*storage.Deadline{{Time: mon.Add(47 * time.Hour).Unix()}, {Time: mon.Add(143 * time.Hour).Unix()}} // вторник и суббота
	got := weekView(lessons, nil, mon, mon, t.b.cfg.Location, ds)
	t.want(got, "Вт, 22.12</b> · 🔥 плотный день\n📌 сдать: 1 дедлайн", "окно 12:10–14:20", "Сб, 26.12</b>\n📌 сдать: 1 дедлайн\n😴 пар нет", "Всего 4 пары, 1 окно (2 ч 10 мин)")
	if strings.Count(got, "плотный") != 1 || strings.Contains(weekView(lessons, nil, mon, mon, t.b.cfg.Location, nil), "плотный") {
		t.Errorf("нагрузка:\n%s", got)
	}

	// Личные дедлайны видны в неделе только хозяину.
	t.at("2026-12-21 10:00")
	t.b.store.Update(func(s *storage.State) {
		s.Personal["m1"] = &storage.Deadline{ID: -1, Kind: personalKind, OwnerID: 11, Time: mon.Add(47 * time.Hour).Unix()}
	})
	if strings.Contains(t.b.weekScreen(mon, 0).text, "сдать") || !strings.Contains(t.b.weekScreen(mon, 11).text, "сдать") {
		t.Error("личный дедлайн в неделе")
	}
}
