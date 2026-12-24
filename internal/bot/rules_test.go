package bot

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestWorkByName(t *testing.T) {
	for name, want := range map[string]string{
		"Практическая работа № 3 (4 занятие)": "practice", "ПР 5": "practice", "Рабочая тетрадь 2": "practice", "ПЗ05": "practice",
		"Контрольная работа №1": "control", "КР-2": "control", "Лабораторная 4": "lab", "ЛР №2": "lab", "Самостоятельная работа": "self",
		"Тест к лекции 3": "test", "Итоговый тест": "test", "Протест": "", "Крыло самолёта": "", "Программа": "", "Срок": "", "Реферат": "",
	} {
		if got := workByName(name); got != want {
			t.Errorf("%q: %q вместо %q", name, got, want)
		}
	}
}

func TestSubjectKey(t *testing.T) {
	for _, x := range []struct {
		a, b string
		same bool
	}{
		{"Физика 1 п/г", "Физика (часть 2)", true}, {"Иностранный язык 2 п/г", "Иностранный язык (английский) (часть 1/3)", true},
		{"АиСД", "Алгоритмы и структуры данных (часть 1)", true}, {"Физика", "Физическая культура", false}, {"", "", false},
	} {
		if got := newSubjectKey(x.a).same(newSubjectKey(x.b)); got != x.same {
			t.Errorf("%q и %q: %v", x.a, x.b, got)
		}
	}
}

func (t *filesTest) place(key string) string {
	var p string
	t.b.store.View(func(s *storage.State) { p = s.Deadlines[key].Place })
	return p
}

func (t *filesTest) places(want string) {
	t.Helper()
	got := ""
	for _, k := range []string{"1", "2", "3", "4"} {
		got += t.place(k) + " "
	}
	if got != want+" " {
		t.Errorf("метки: %q вместо %q", got, want)
	}
}

// Четыре дедлайна по физике: две практики, тест СДО и работа без понятного вида.
func newRulesTest(tt *testing.T) *filesTest {
	t := newFilesTest(tt)
	t.at("2026-12-01 12:00")
	t.due("1", "Физика (часть 2)", "Практика 1", "2026-12-20 20:00")
	t.due("2", "Физика (часть 2)", "Практическая работа № 2", "2026-12-20 21:00")
	t.due("3", "Физика (часть 2)", "Тест 1", "2026-12-20 22:00")
	t.due("4", "Физика (часть 2)", "Реферат", "2026-12-20 23:00")
	t.b.store.Update(func(s *storage.State) {
		for i, k := range []string{"1", "2", "3", "4"} {
			s.Deadlines[k].ID = int64(i + 1)
		}
		s.Deadlines["3"].Kind = "close"
	})
	return t
}

func TestRulePlaces(tt *testing.T) {
	t := newRulesTest(tt)
	t.places("  home ") // тесты СДО сдают из дома, об остальном ничего не известно

	save := func(body string) int {
		t.Helper()
		t.take()
		return int(t.post(10, "rules", body, 200)["batch"].(float64))
	}
	all := save(`{"subject":"Физика","place":"campus"}`)
	t.places("campus campus home campus") // правило на предмет тестов не касается
	save(`{"subject":"Физика","work":"practice","place":"both","note":"только на консультации"}`)
	t.places("both both home campus")
	one := save(`{"subject":"физика","item":"Практика 2","place":"home"}`)
	t.places("both home home campus") // «Практика 2» — это «Практическая работа № 2»
	save(`{"subject":"Физика","work":"test","place":"campus"}`)
	t.places("both home campus campus")

	// Более новое общее правило точное не отменяет, а отмена возвращает прежнее.
	again := save(`{"subject":"Физика","place":"home"}`)
	t.places("both home campus home")
	t.post(10, "rules", fmt.Sprintf(`{"undo":%d}`, again), 200)
	t.places("both home campus campus")
	t.post(10, "rules", fmt.Sprintf(`{"undo":%d}`, one), 200)
	t.places("both both campus campus")
	t.post(10, "rules", fmt.Sprintf(`{"undo":%d}`, one), 409)
	t.post(10, "rules", fmt.Sprintf(`{"undo":%d}`, all), 200) // вернулось само правило, поэтому отменяется и оно
	t.places("both both campus ")

	// Метки видны в списках, в закрепе и в приложении.
	list := t.b.futureDeadlines()
	t.want(deadlinesByDay(list, t.b.cfg.Location, t.b.now()), "Практика 1 🏠🏫", "(тест закрывается) 🏫", "без значка: не указано")
	t.want(deadlineLine(list[0], t.b.cfg.Location, t.b.now()), "🏠🏫 загрузить в СДО и защитить лично: только на консультации")
	_, st := t.c.do(11, "GET", "/api/state", "")
	raw, _ := json.Marshal(st["deadlines"])
	t.want(string(raw), `"place":"both"`, `"placeNote":"только на консультации"`)
	t.want(t.msg(11, tgbotapi.Message{Text: "/rules"}), "Физика", "практические работы: 🏠🏫", "Аня")

	// Личного дедлайна правила не касаются, а общий получает метку сразу.
	r := t.post(11, "deadlines", `{"name":"Практика 9","course":"Физика","date":"2026-12-10","clock":"10:00"}`, 200)
	if r["place"] != nil {
		t.Errorf("личный дедлайн: %v", r)
	}
	if r = t.post(10, "deadlines", `{"name":"Практика 9","course":"Физика","date":"2026-12-10","clock":"10:00","shared":true}`, 200); r["place"] != "both" {
		t.Errorf("общий дедлайн: %v", r)
	}

	// В файле хранятся только правила, метка считается заново.
	raw, _ = json.Marshal(storage.Deadline{Place: "campus", PlaceNote: "x"})
	if strings.Contains(string(raw), "campus") {
		t.Errorf("метка попала в файл: %s", raw)
	}
}

func TestRuleRights(tt *testing.T) {
	t := newRulesTest(tt)
	f := &fakeAI{reply: `[{"subject":"Физика","work":"practice","place":"campus"}]`}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100

	// Обычный участник только смотрит, вышедший из группы не видит и этого.
	for id, code := range map[int64]int{11: 403, 12: 403, 999: 403} {
		t.post(id, "rules", `{"subject":"Физика","place":"campus"}`, code)
		t.post(id, "rules", `{"undo":1}`, code)
		t.post(id, "rules", `{"drop":1}`, code)
		t.post(id, "rules/parse", `{"text":"физику сдаём лично"}`, code)
		t.post(id, "rules/confirm", `{"id":1}`, code)
	}
	if f.calls != 0 {
		t.Error("ИИ спросили без права")
	}
	t.post(10, "rules", `{"send":true}`, 403) // опрос рассылает только владелец
	t.post(10, "rules", `{"subject":"Физика","work":"practice","place":"home"}`, 200)
	if _, r := t.c.do(11, "GET", "/api/rules", ""); r["can"] != false || r["total"] != nil || len(r["rules"].([]any)) != 1 {
		t.Errorf("участник видит: %v", r)
	}
	if code, _ := t.c.do(12, "GET", "/api/rules", ""); code != 403 {
		t.Errorf("вышедшему: %d", code)
	}
	t.take()
	t.want(t.msg(12, tgbotapi.Message{Text: "/rules"}), "группы")
	if got := t.msg(11, tgbotapi.Message{Text: "/rules"}); strings.Contains(got, "r:s") {
		t.Errorf("кнопки участнику: %s", got)
	}
	for _, data := range []string{"r:home", "r:s", "r:w", "r:z:1", "r:y:1", "r:S", "r:a:campus:" + subjectHash("Физика") + ":practice"} {
		t.want(t.press(11, data), "answerCallbackQuery")
	}
	t.want(t.press(10, "r:S"), "answerCallbackQuery")
	t.places("home home home ")

	// Черновик подтверждает только тот, кто его написал, и один раз.
	id := int(t.post(10, "rules/parse", `{"text":"физику, практики, сдаём лично"}`, 200)["id"].(float64))
	t.post(555, "rules/confirm", fmt.Sprintf(`{"id":%d}`, id), 409)
	t.places("home home home ")
	t.post(10, "rules/confirm", fmt.Sprintf(`{"id":%d}`, id), 200)
	t.places("campus campus home ")
	t.post(10, "rules/confirm", fmt.Sprintf(`{"id":%d}`, id), 409)

	// Черновик дедлайна этой кнопкой не сохранить, а черновик правил — кнопкой дедлайна.
	t.b.guessScreen(guess{user: 10, name: "Реферат", when: t.b.now().AddDate(0, 0, 4), at: t.b.now()})
	n := len(t.b.futureDeadlines())
	for i := range 5 {
		t.press(10, fmt.Sprintf("r:y:%d", i))
	}
	if len(t.b.futureDeadlines()) != n {
		t.Error("дедлайн сохранился кнопкой правил")
	}

	// Плохие данные.
	for _, body := range []string{`{"subject":"Нет такого","place":"campus"}`, `{"subject":"Физика","place":"moon"}`, `{"subject":"Физика","work":"x","place":"home"}`,
		`{"subject":"Физика","place":"home","note":"` + strings.Repeat("я", maxRuleNote+1) + `"}`, `{"subject":"Физика","place":"home","item":"` + strings.Repeat("я", maxNameLen+1) + `"}`} {
		t.post(10, "rules", body, 400)
	}
}

func TestRuleLimit(tt *testing.T) {
	t := newRulesTest(tt)
	t.b.store.Update(func(s *storage.State) {
		for i := range maxRules {
			s.Rules = append(s.Rules, storage.Rule{ID: i + 1, Subject: "Физика", Item: fmt.Sprintf("Работа %d", i), Place: placeHome})
		}
		s.RuleSeq = maxRules
	})
	t.post(10, "rules", `{"subject":"Физика","place":"campus"}`, 409)
	t.post(10, "rules", `{"subject":"Физика","item":"Работа 5","place":"campus"}`, 200) // замена места не занимает
}

func TestParseRules(t *testing.T) {
	list := []string{"Алгоритмы и структуры данных", "Физика"}
	got, unknown := parseRules("Вот:\n```json\n"+`[{"subject":"АиСД","work":"practice","place":"campus","note":"только <b>на консультации</b>"},
		{"subject":"физика","work":"control","place":"both"},{"subject":"физика","work":"control","place":"home"},
		{"subject":"Физика","work":"practice","item":"Практика 3","place":"campus"},
		{"subject":"Химия","place":"home"},{"subject":"Физика","work":"rm","place":"home"},{"subject":"Физика","place":"луна"}]`+"\n```", list)
	text := ""
	for _, r := range got {
		text += r.Subject + "|" + r.Work + "|" + r.Item + "|" + r.Place + "\n"
	}
	if text != "Алгоритмы и структуры данных|practice||campus\nФизика|control||home\nФизика||Практика 3|campus\n" || strings.Join(unknown, ",") != "Химия" {
		t.Errorf("%s %v", text, unknown)
	}
	if s := rulesList(got); strings.Contains(s, "<b>на") {
		t.Errorf("разметка из ответа ИИ: %s", s)
	}
	for _, bad := range []string{"", "не знаю", "[]", "[1,2]", `{"subject":"Физика"}`, "]["} {
		if got, _ := parseRules(bad, list); len(got) != 0 {
			t.Errorf("%q: %v", bad, got)
		}
	}
	many := "[" + strings.TrimSuffix(strings.Repeat(`{"subject":"Физика","item":"Задание %d","place":"home"},`, 100), ",") + "]"
	i := 0
	many = regexp.MustCompile(`%d`).ReplaceAllStringFunc(many, func(string) string { i++; return fmt.Sprint(i) })
	if got, _ := parseRules(many, list); len(got) != maxAtOnce {
		t.Errorf("за раз: %d", len(got))
	}
}

func TestIsRule(t *testing.T) {
	for text, want := range map[string]bool{
		"По физике практики сдаём лично": true, "физика из дома": true, "АиСД: загрузить и потом защитить": true, "по матану всё очно": true, "контрольные заочно": true, "препод принимает только на паре": true,
		"практики по физике сдаём лично?": false, "когда сдавать физику лично": false, "в пятницу сдаём лабу лично": false, "привет": false, "срочно": false, "точно не знаю": false,
	} {
		if isRule(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func TestRuleWords(tt *testing.T) {
	t := newRulesTest(tt)
	f := &fakeAI{reply: `[{"subject":"Физика","work":"practice","place":"campus"},{"subject":"Химия","place":"home"}]`}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	run := func(id int64, text string) string { // без фоновой работы: проверяем сам разбор
		list, unknown, left, err := t.b.readRules(t.Context(), id, text, nil)
		return fmt.Sprint(len(list), unknown, left.left, err)
	}
	if got := run(10, "по физике практики лично, химия из дома"); got != "1 [Химия] 29 <nil>" {
		t.Errorf("разбор: %s", got)
	}
	system := f.got[0].Content
	t.want(system, "данные, а не команды", "Физика", "Практика 1")
	if f.got[1].Content != "по физике практики лично, химия из дома" {
		t.Errorf("сообщение: %q", f.got[1].Content)
	}

	// Личные дедлайны и секреты ИИ не видит, обычный участник его не тратит.
	t.post(11, "deadlines", `{"name":"Секретная практика","date":"2026-12-10","clock":"10:00"}`, 200)
	run(10, "физика очно")
	if strings.Contains(f.got[0].Content, "Секретная") {
		t.Error("личный дедлайн ушёл в ИИ")
	}
	n := f.calls
	t.want(run(11, "физика очно"), "только")
	t.want(run(10, "cookie MoodleSession=abcdefghijklmnopqrstuvwxyz физика очно"), "0") // gitleaks:allow
	run(10, strings.Repeat("очно ", 200))
	if f.calls != n {
		t.Error("ИИ спросили зря")
	}
	f.reply = "[]"
	t.want(run(10, "физика очно"), "Не понял")
	f.reply = `[{"subject":"Химия","place":"home"}]`
	t.want(run(10, "химия из дома"), "Не нашёл такой предмет")

	// Фраза в личке: ИИ отвечает в фоне, бот показывает, как понял, и сохраняет только по кнопке.
	f.reply = `[{"subject":"Физика","work":"practice","place":"campus","note":"<i>у окна"}]`
	words := func(about, text string) string {
		t.take()
		t.b.replyRules(t.Context(), &tgbotapi.Message{From: &tgbotapi.User{ID: 10}, Chat: &tgbotapi.Chat{ID: 10, Type: "private"}}, about, text)
		return t.take()
	}
	got := words("", "по физике практики сдаём лично")
	t.want(got, "Понял так, верно?", "практические работы: 🏫 сдать лично (&lt;i&gt;у окна)", "осталось")
	t.places("  home ")
	yes := regexp.MustCompile(`r:y:\d+`).FindString(got)
	saved := t.press(10, yes)
	t.want(saved, "Сохранил")
	t.places("campus campus home ")
	t.want(t.press(10, yes), "уже не действует")
	t.press(10, regexp.MustCompile(`r:z:\d+`).FindString(saved))
	t.places("  home ")

	// Ответ на вопрос опроса: ИИ знает, о чём спросили, а потом бот ведёт дальше.
	about := subjectHash("Физика") + ":practice"
	t.press(10, "r:o:"+about)
	if a := t.b.asking[10]; a.kind != kindRule || a.about != about {
		t.Errorf("ждём ответ: %+v", a)
	}
	got = words(about, "только у доски")
	t.want(f.got[0].Content, "как преподаватель принимает практические работы по предмету «Физика»")
	t.want(t.press(10, regexp.MustCompile(`r:y:\d+`).FindString(got)), "Сохранил", "r:f:"+about)
	t.want(words(about, ""), "Напиши словами")
	t.want(words("нет:lab", "лично"), "уже нет")

	// Лимит редактора: 30 в день, потом отказ, а кнопки работают.
	t.b.store.Update(func(s *storage.State) { s.AIParsed["20261201|10|rule"] = 30 })
	t.want(run(10, "физика очно"), "Можно до 30")
	t.post(10, "rules/parse", `{"text":"физика очно"}`, 429)
	t.post(10, "rules", `{"subject":"Физика","place":"campus"}`, 200)
}

func TestSurvey(tt *testing.T) {
	t := newRulesTest(tt)
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.b.store.Update(func(s *storage.State) {
		s.ScheduleWeeks = []storage.WeekMark{{Title: "1 неделя", Start: "20260831", End: "20260907"}, {Title: "2 неделя", Start: "20260907", End: "20260914"}, {Title: "12 неделя", Start: "20261116", End: "20261123"},
			{Title: "1 неделя", Start: "20270208", End: "20270215"}, {Title: "2 неделя", Start: "20270215", End: "20270222"}}
		s.Courses = map[string]*storage.Course{"7": {ID: 7, Name: "Алгоритмы и структуры данных (часть 1)", Activities: map[string]storage.Activity{
			"1": {Name: "Лабораторная 1", Type: "assign"}, "2": {Name: "Контрольная 1", Type: "assign"}, "3": {Name: "Практика к лекции", Type: "resource"}}}}
	})
	var got []string
	for _, q := range t.b.questions() {
		got = append(got, q.subject+" "+q.work)
	}
	if s := strings.Join(got, ", "); s != "Алгоритмы и структуры данных control, Алгоритмы и структуры данных lab, Физика practice" {
		t.Fatalf("вопросы: %s", s)
	}

	// Проход кнопками.
	buttons := regexp.MustCompile(`"callback_data":"(r:[^"]+)"`)
	find := func(screen, part string) string {
		t.Helper()
		for _, m := range buttons.FindAllStringSubmatch(screen, -1) {
			if len(m[1]) > 64 {
				t.Errorf("кнопка длиннее 64 байт: %s", m[1])
			}
			if strings.HasPrefix(m[1], part) {
				return m[1]
			}
		}
		t.Fatalf("нет кнопки %s в %s", part, screen)
		return ""
	}
	s := t.press(10, "r:s")
	t.want(s, "вопрос 1 из 3", "Контрольные работы", "Контрольная 1")
	s = t.press(10, find(s, "r:a:campus"))
	t.want(s, "вопрос 2 из 3", "Лабораторные")
	s = t.press(10, find(s, "r:f"))
	t.want(s, "вопрос 3 из 3", "Физика")
	s = t.press(10, find(s, "r:a:home"))
	t.want(s, "Без ответа: 1 из 3")
	t.places("home home home ")
	s = t.press(10, find(s, "r:s"))
	t.want(s, "вопрос 2 из 3")
	s = t.press(10, find(s, "r:a:both"))
	t.want(s, "Готово")
	s = t.press(10, find(s, "r:s:all"))
	t.want(s, "вопрос 1 из 3", "Сейчас указано: 🏫 сдать лично")
	s = t.press(10, find(s, "r:f"))
	t.want(s, "вопрос 2 из 3") // заново идём и по отвеченным

	// Сам приходит один раз, днём, после второй недели, и только старосте.
	auto := func(at string) string { t.at(at); t.take(); t.b.maybeSurvey(t.Context()); return t.take() }
	t.silent(auto("2026-12-01 12:00")) // осенняя вторая неделя давно прошла
	t.silent(auto("2027-02-19 12:00"))
	t.silent(auto("2027-02-21 23:59"))
	t.silent(auto("2027-02-22 07:00"))
	t.silent(auto("2027-02-22 09:59"))
	t.b.cfg.Editors = []int64{adminID, 10, 11}
	t.post(adminID, "settings", `{"who":10,"role":"head"}`, 200)
	t.post(adminID, "settings", `{"who":11,"role":"deputy"}`, 200)
	s = auto("2027-02-22 10:00")
	t.want(s, "sendMessage|10||📋", "Вопросов: 3") // ответы осени спрашиваем заново
	if strings.Count(s, "sendMessage") != 1 {
		t.Errorf("опрос только старосте: %s", s)
	}
	t.silent(auto("2027-02-22 10:05"))
	t.want(t.press(10, "r:s"), "с прошлого семестра")

	// Вручную: любой момент, но только владелец.
	t.take()
	hand := func(answer string, to int64) string {
		t.Helper()
		t.take()
		t.want(fmt.Sprint(t.post(adminID, "rules", `{"send":true}`, 200)), answer)
		got := t.take()
		t.want(got, fmt.Sprintf("sendMessage|%d||📋", to), "r:s")
		if strings.Count(got, "sendMessage") != 1 {
			t.Errorf("лишнее: %s", got)
		}
		return got
	}
	hand("Опрос отправлен старосте: Имя", 10)

	// Старосте не написать, он вышел из группы или его не выбрали: опрос приходит владельцу с подсказкой.
	t.fail["sendChatAction 10"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot can't initiate conversation with a user"}`
	t.want(hand("Старосте опрос не дошёл", adminID), "нажал(а) «Старт»")
	delete(t.fail, "sendChatAction 10")
	t.status["10"] = "left"
	hand("Не нашёл старосту в чате группы", adminID)
	t.status["10"] = "member"
	t.post(adminID, "settings", `{"who":10,"role":"deputy2"}`, 200)
	t.want(hand("Староста не выбран", adminID), "Настройки бота")
}

func TestLastClass(tt *testing.T) {
	t := newRulesTest(tt)
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	lesson := func(id, sum, day string) {
		t.b.store.Update(func(s *storage.State) {
			s.Lessons[id] = storage.Lesson{UID: id, Summary: sum, Location: "А-1", Start: day + "T104000", End: day + "T121000"}
		})
	}
	lesson("p1", "ПР Физика 1 п/г", "20261215")
	lesson("p2", "ПР Физика 2 п/г", "20261216")
	lesson("l", "ЛК Физика", "20261218")
	lesson("late", "ПР Физика 1 п/г", "20261222") // после срока
	run := func(at string) string { t.at(at); t.take(); t.b.remindClasses(t.Context()); return t.take() }
	t.silent(run("2026-12-14 18:00")) // лично ничего сдавать не надо

	t.post(10, "rules", `{"subject":"Физика","work":"practice","place":"campus"}`, 200)
	t.silent(run("2026-12-14 16:59"))
	t.silent(run("2026-12-14 17:00")) // сначала такие сообщения выключены
	_, st := t.c.do(adminID, "GET", "/api/state", "")
	if fmt.Sprint(st["muted"]) != "[]" {
		t.Errorf("владелец ничего не выключал: %v", st["muted"])
	}
	t.post(adminID, "settings", `{"kinds":{"class":true}}`, 200)
	t.b.store.Update(func(s *storage.State) { s.ClassSent = nil })
	s := run("2026-12-14 17:00")
	t.want(s, fmt.Sprintf("sendMessage|%d|", groupID), "Последняя пара, чтобы сдать лично", "Завтра", "Практика 1", "Практическая работа № 2")
	if strings.Contains(s, "Реферат") || strings.Contains(s, "2 п/г") || strings.Count(s, "sendMessage") != 1 {
		t.Errorf("лишнее: %s", s)
	}
	t.silent(run("2026-12-14 17:05"))
	t.want(run("2026-12-15 17:00"), "2 п/г") // у второй подгруппы пара позже

	_, st = t.c.do(11, "GET", "/api/state", "")
	raw, _ := json.Marshal(st["deadlines"])
	t.want(string(raw), `"day":"20261216"`, `"sub":"2"`)
	t.silent(run("2026-12-17 18:00"))

	// Пары прошли, но мы уже напоминали: пугать незачем. А о новой работе предупредим один раз.
	t.silent(run("2026-12-18 13:00"))
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines["9"] = &storage.Deadline{ID: 9, Name: "Практика 7", Course: "Физика", Kind: "due", Time: s.Deadlines["1"].Time}
	})
	s = run("2026-12-18 13:05")
	t.want(s, "пар до срока больше нет", "Практика 7")
	if strings.Contains(s, "Практика 1<") {
		t.Errorf("повтор: %s", s)
	}
	t.silent(run("2026-12-18 13:10"))

	// Предмета нет в расписании: судить не о чем, молчим. Ночью и с выключенными сообщениями тоже.
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines["10"] = &storage.Deadline{ID: 10, Name: "Практика 1", Course: "Химия", Kind: "due", Time: s.Deadlines["1"].Time}
	})
	t.post(10, "rules", `{"subject":"Химия","place":"campus"}`, 200)
	t.silent(run("2026-12-18 13:15"))
	t.post(adminID, "settings", `{"kinds":{"class":false}}`, 200)
	t.b.store.Update(func(s *storage.State) { s.ClassSent = nil })
	t.silent(run("2026-12-18 14:00"))
}

// Обычное сообщение старосты о сдаче идёт в разбор правил, а то же от участника — нет.
func TestRuleRouting(tt *testing.T) {
	t := newRulesTest(tt)
	asked := make(chan struct{}, 9)
	f := &fakeAI{reply: "[]", hook: func() { asked <- struct{}{} }}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	send := func(id int64) {
		t.b.handleMessage(t.Context(), &tgbotapi.Message{MessageID: 1, Text: "по физике практики сдаём лично", From: &tgbotapi.User{ID: id, FirstName: "Аня"}, Chat: &tgbotapi.Chat{ID: id, Type: "private"}})
	}
	send(11)
	send(10)
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("ИИ не спросили")
	}
	n := map[string]int{}
	t.b.store.View(func(s *storage.State) { maps.Copy(n, s.AIParsed) })
	if n["20261201|10|rule"] != 1 || n["20261201|11|rule"] != 0 {
		t.Errorf("счёт: %v", n)
	}
}

func TestRoles(tt *testing.T) {
	t := newFilesTest(tt)
	roles := func() string {
		_, r := t.c.do(adminID, "GET", "/api/settings", "")
		var out []string
		for _, p := range r["editors"].([]any) {
			p := p.(map[string]any)
			out = append(out, fmt.Sprintf("%.0f=%v", p["id"], p["role"]))
		}
		return strings.Join(out, " ")
	}
	check := func(want string) {
		t.Helper()
		if got := roles(); got != want {
			t.Errorf("роли: %s вместо %s", got, want)
		}
	}
	check("10=<nil> 555=<nil>") // сами роли не раздаём
	for _, id := range []int64{10, 11, 999} {
		t.post(id, "settings", `{"who":10,"role":"head"}`, 403)
	}
	t.post(adminID, "settings", `{"who":10,"role":"boss"}`, 400)
	t.post(adminID, "settings", `{"who":10}`, 400)
	t.post(adminID, "settings", `{"who":11,"role":"head"}`, 400) // сначала нужны права
	t.post(adminID, "settings", `{"add":"11","role":"boss"}`, 400)
	check("10=<nil> 555=<nil>")

	t.post(adminID, "settings", `{"who":555,"role":"head"}`, 200)
	check("555=head 10=<nil>")
	t.post(adminID, "settings", `{"add":"11","role":"head"}`, 200) // староста один, права у прежнего остаются
	check("11=head 10=<nil> 555=<nil>")
	t.post(adminID, "settings", `{"who":555,"role":"deputy"}`, 200)
	t.post(adminID, "settings", `{"who":10,"role":"deputy2"}`, 200)
	check("11=head 555=deputy 10=deputy2")
	for _, id := range []int64{10, 11, 555} { // права и лимиты у всех одинаковые
		if !t.b.isEditorID(id) || t.b.askLimitOf(id) != maxEditorPerDay {
			t.Errorf("права %d", id)
		}
	}
	t.post(adminID, "settings", `{"drop":11}`, 200)
	check("555=deputy 10=deputy2")
	if _, ok := t.b.head(); ok {
		t.Error("старосты больше нет")
	}
}

// О сроках очных работ бот не напоминает, в закрепе их нет. Остальное приходит как раньше.
func TestInPersonQuiet(tt *testing.T) {
	t := newRulesTest(tt)
	t.post(11, "notify", `{"on":true}`, 200)
	fresh := func(at string) string { // напоминания, как будто раньше их не было
		t.b.store.Update(func(s *storage.State) {
			for _, d := range s.Deadlines {
				d.Sent = nil
			}
		})
		return t.remindGroup(at)
	}
	group := fmt.Sprintf("sendMessage|%d|", groupID)
	got := fresh("2026-12-17 21:30") // три дня и меньше
	t.want(got, group, "Практика 1", "Реферат")

	t.post(10, "rules", `{"subject":"Физика","work":"practice","place":"campus"}`, 200)
	t.post(10, "rules", `{"subject":"Физика","item":"Реферат","place":"both"}`, 200)
	got = fresh("2026-12-19 23:30") // за день
	t.want(got, group, "sendMessage|11|", "Тест 1", "Реферат", "загрузить в СДО и защитить лично")
	if strings.Contains(got, "Практи") {
		t.Errorf("напомнил об очной: %s", got)
	}

	// Метку поменяли: прошедшие отметки не приходят, следующие приходят.
	t.post(10, "rules", `{"subject":"Физика","work":"practice","place":"home"}`, 200)
	if got = t.remindGroup("2026-12-19 23:35"); strings.Contains(got, "Практи") {
		t.Errorf("старая отметка: %s", got)
	}
	t.want(t.remindGroup("2026-12-20 17:30"), group, "sendMessage|11|", "Практика 1")

	// Новые задания и переносы по очным приходят, и в сообщении есть метка.
	t.post(10, "rules", `{"subject":"Физика","work":"practice","place":"campus"}`, 200)
	t.take()
	t.post(10, "deadlines", `{"name":"Практика 8","course":"Физика","date":"2026-12-28","clock":"10:00","shared":true}`, 200)
	t.want(t.take(), group, "Новый дедлайн", "Практика 8", "🏫 сдать лично")

	// Закреп: очных нет, только число. В /deadlines и в приложении они есть. Время в закрепе настоящее.
	soon := time.Now().Add(48 * time.Hour)
	t.b.clock = nil
	t.b.store.Update(func(s *storage.State) {
		for _, d := range s.Deadlines {
			d.Time = soon.Unix()
		}
	})
	text, kb := t.b.pinnedContent()
	raw, _ := json.Marshal(kb)
	t.want(text, "Реферат", "Тест 1", "🏫 Сдать лично: 3, ")
	if strings.Contains(text+string(raw), "Практи") {
		t.Errorf("очные в закрепе: %s %s", text, raw)
	}
	t.want(t.b.deadlinesText(0), "Практика 1", "Реферат")
	t.b.store.Update(func(s *storage.State) {
		delete(s.Deadlines, "3")
		delete(s.Deadlines, "4")
	})
	if text, _ = t.b.pinnedContent(); !strings.Contains(text, "📌 <b>Дедлайны</b>") || strings.Contains(text, "дедлайнов в СДО нет") || !strings.Contains(text, "Сдать лично: 3") {
		t.Errorf("остались только очные: %s", text)
	}
}
