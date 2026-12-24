package bot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func (t *filesTest) at(s string) {
	t.Helper()
	when, err := time.ParseInLocation("2006-01-02 15:04", s, t.b.cfg.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.b.clock = func() time.Time { return when }
}

func (t *filesTest) post(id int64, path, body string, code int) map[string]any {
	t.Helper()
	got, r := t.c.do(id, "POST", "/api/"+path, body)
	if got != code {
		t.Errorf("%s %s: код %d вместо %d: %v", path, body, got, code, r)
	}
	return r
}

// ---------- экзамены ----------

func TestExamReminders(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	exam := func(uid, cat, title, start, end string) {
		t.b.store.Update(func(s *storage.State) {
			s.Lessons[uid] = storage.Lesson{UID: uid, Category: cat, Summary: cat + " " + title, Location: "А-1", Start: start, End: end}
		})
	}
	exam("e", "Э", "Физика", "20270115T090000", "20270115T103000")
	exam("e2", "Э", "Физика", "20270115T104000", "20270115T121000") // вторая пара того же экзамена
	exam("k", "Конс", "Физика", "20270114T090000", "20270114T103000")
	if _, title := splitType(t.b.lessonOf("e")); title != "Физика" || !isControl(t.b.lessonOf("e")) || !isControl(t.b.lessonOf("k")) {
		t.Fatal("тип занятия не распознан")
	}
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.take()
	run := func(at string) string { t.at(at); t.b.remindExams(ctx); return t.take() }
	for _, at := range []string{"2027-01-07 12:00", "2027-01-08 07:00", "2027-01-08 08:30"} { // рано, ночь, до девяти
		if got := run(at); got != "" {
			t.Errorf("%s: %s", at, got)
		}
	}
	got := run("2027-01-08 09:05")
	t.want(got, fmt.Sprintf("sendMessage|%d", groupID), "через 7 дней", "09:00", "Физика", "А-1")
	if strings.Contains(got, "10:40") || strings.Contains(got, "онсультация") {
		t.Errorf("лишнее: %s", got)
	}
	if got := run("2027-01-10 12:00"); got != "" {
		t.Errorf("повтор: %s", got)
	}
	t.want(run("2027-01-12 09:00"), "через 3 дня")
	t.want(run("2027-01-13 09:00"), "онсультация", "завтра")
	t.want(run("2027-01-14 09:00"), "Экзамен", "завтра")
	if got := run("2027-01-14 20:00") + run("2027-01-15 09:30"); got != "" {
		t.Errorf("после напоминания накануне: %s", got)
	}

	// Перенесли на другой день — напоминаем заново. Выключенное не приходит и потом не догоняет.
	exam("e", "Э", "Физика", "20270118T090000", "20270118T103000")
	t.want(run("2027-01-15 13:00"), "через 3 дня")
	t.b.saveSettings(func(s *storage.Settings) { s.Muted = map[string]bool{muteExams: true} })
	if got := run("2027-01-17 12:00"); got != "" {
		t.Errorf("выключено, а пришло: %s", got)
	}
	t.b.saveSettings(func(s *storage.Settings) { s.Muted = nil })
	if got := run("2027-01-17 13:00"); got != "" {
		t.Errorf("догнало: %s", got)
	}
}

func (b *Bot) lessonOf(uid string) (l storage.Lesson) {
	b.store.View(func(s *storage.State) { l = s.Lessons[uid] })
	return l
}

// ---------- настройки ----------

func TestSettings(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	t.post(10, "settings", `{"reset":true}`, 403)
	code, r := t.c.do(adminID, "GET", "/api/settings", "")
	if raw := fmt.Sprint(r["editors"], r["suggest"]); code != 200 || !strings.Contains(raw, "Имя") || !strings.Contains(raw, "Олег") || strings.Contains(raw, "Ира") || strings.Contains(raw, "бот") || r["changed"] != false {
		t.Errorf("настройки: %d %v", code, r)
	}

	// Права: 11 участник, 12 вышел.
	t.post(adminID, "settings", `{"add":"12"}`, 400)
	t.post(adminID, "settings", `{"add":"вася"}`, 400)
	t.post(adminID, "settings", `{"add":"10"}`, 400)
	t.post(adminID, "settings", `{"add":" 11 "}`, 200)
	if !t.b.isEditorID(11) || !t.b.isEditorID(10) {
		t.Error("права не выдались")
	}
	t.post(adminID, "settings", `{"drop":10}`, 200)
	if t.b.isEditorID(10) || !t.b.isEditorID(11) || !t.b.isEditorID(555) || !t.b.isEditorID(adminID) {
		t.Error("права не убрались")
	}

	// Тихие часы.
	t.post(adminID, "settings", `{"quiet":"25:00-08:00"}`, 400)
	t.post(adminID, "settings", `{"quiet":"08:00-08:00"}`, 400)
	t.post(adminID, "settings", `{"quiet":"22:30-07:00"}`, 200)
	t.at("2026-12-24 22:45")
	if !t.b.quietNow() || t.b.quietText() != "22:30–07:00" {
		t.Error("тихие часы не поменялись")
	}
	t.post(adminID, "settings", `{"quiet":"off"}`, 200)
	if t.b.quietNow() {
		t.Error("тихие часы не выключились")
	}

	// Напоминания выключены: в группу тихо, личные приходят, после включения старое не догоняет.
	t.post(adminID, "settings", `{"kinds":{"remind":false,"чужое":false}}`, 200)
	due := t.b.now().Add(2 * time.Hour).Unix()
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines["1"] = &storage.Deadline{ID: 1, Name: "общий", Time: due, Sent: map[string]bool{}}
		s.Personal["m1"] = &storage.Deadline{ID: -1, Name: "личный", Kind: personalKind, OwnerID: 11, Time: due, Sent: map[string]bool{}}
	})
	t.take()
	t.b.sendReminders(ctx)
	if got := t.take(); strings.Contains(got, "общий") || !strings.Contains(got, "личный") {
		t.Errorf("напоминания: %s", got)
	}
	if _, st := t.c.do(11, "GET", "/api/state", ""); fmt.Sprint(st["muted"]) != "[remind]" {
		t.Errorf("приложению: %v", st["muted"])
	}

	// Перезапуск помнит, сброс возвращает .env.
	b := &Bot{cfg: t.b.cfg, store: t.b.store}
	if b.loadSettings(); !b.isEditorID(11) || !b.muted(muteRemind) {
		t.Error("забыл после перезапуска")
	}
	t.post(adminID, "settings", `{"reset":true}`, 200)
	t.b.sendReminders(ctx)
	if got := t.take(); t.b.isEditorID(11) || !t.b.isEditorID(10) || t.b.muted(muteRemind) || strings.Contains(got, "общий") {
		t.Errorf("сброс: %s", got)
	}
}

// ---------- дедлайн текстом ----------

func TestFreeText(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-24 12:00") // четверг
	f := &fakeAI{reply: "```json\n{\"date\":\"2026-12-25\",\"time\":\"\",\"course\":\"АиСД\",\"name\":\"Реферат <b>\"}\n```"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	parse := func(id int64, text string, code int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text})
		return t.post(id, "deadlines/parse", string(body), code)
	}
	r := parse(11, "в пятницу сдать реферат по аисд", 200)
	if r["date"] != "2026-12-25" || r["clock"] != "23:59" || r["course"] != "Алгоритмы и структуры данных" || r["name"] != "Реферат <b>" {
		t.Errorf("разбор: %v", r)
	}
	if sent := fmt.Sprint(f.got); !strings.Contains(sent, "пятница 2026-12-25") || !strings.Contains(sent, "Физика") || strings.Contains(sent, "Аня") {
		t.Errorf("запрос к ИИ: %s", sent)
	}

	// К ИИ не идёт: простая запись, без срока, с ключом или ссылкой, чужой.
	calls := f.calls
	if r := parse(11, "завтра 10:00 физика: лаба 2", 200); r["course"] != "Физика" || r["clock"] != "10:00" || r["name"] != "лаба 2" {
		t.Errorf("простая запись: %v", r)
	}
	parse(11, "привет, как дела", 422)
	parse(11, "завтра "+strings.Repeat("a1", 20), 400)
	parse(11, "завтра "+strings.Repeat("много слов ", 60), 400)
	parse(12, "в пятницу реферат", 403)
	if f.calls != calls {
		t.Error("лишний запрос к ИИ")
	}

	// Плохие ответы модели.
	for _, reply := range []string{`{"date":""}`, "не знаю", `{"date":"2026-12-20","name":"x"}`, `{"date":"2036-12-20","name":"x"}`, `{"date":"2026-12-25","name":""}`} {
		f.reply = reply
		parse(11, "в пятницу реферат", 422)
	}
	t.b.store.Update(func(s *storage.State) { s.AIParsed[fmt.Sprintf("20261224|%d", 11)] = maxParsedPerDay })
	parse(11, "в пятницу реферат", 429)

	// Личка: подтверждение кнопкой, второй раз не добавляется, чужому черновик не достаётся.
	g := guess{user: 10, when: t.b.now().Add(30 * time.Hour), course: "Физика", name: "Реферат", at: t.b.now()}
	sc := t.b.guessScreen(g)
	t.want(sc.text, "Добавить дедлайн?", "Реферат")
	t.take()
	t.want(t.press(11, "g:y:1"), "уже не действует")
	t.want(t.press(10, "g:y:1"), "личный дедлайн №1", "Реферат")
	t.want(t.press(10, "g:y:1"), "уже не действует")
	t.b.guessScreen(g)
	t.want(t.press(10, "g:s:2"), fmt.Sprintf("sendMessage|%d", groupID), "Новый дедлайн")
	g.user = 11
	t.b.guessScreen(g)
	t.want(t.press(11, "g:s:3"), "Общие дедлайны добавляют только")
	t.want(t.press(11, "g:n:3"), "Отменил")
	t.want(t.msg(11, tgbotapi.Message{Text: "просто болтаю"}), "напиши, что и когда сдать")

	// Без ИИ понимаем только простые записи, на болтовню молчим.
	t.b.ai = nil
	t.want(t.msg(11, tgbotapi.Message{Text: "завтра сдать реферат"}), "Добавить дедлайн?", "сдать реферат")
	t.want(t.msg(11, tgbotapi.Message{Text: "реферат в пятницу"}), "/add")
	if got := t.msg(11, tgbotapi.Message{Text: "привет"}); got != "" {
		t.Errorf("ответил: %s", got)
	}
}

func TestSameSubject(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want bool
	}{
		{"Физика", "физика", true}, {"Физика (часть 2)", "Физика", true}, {"АиСД", "Алгоритмы и структуры данных", true},
		{"Физика", "Физическая культура", false}, {"Базы данных", "Разработка баз данных", false}, {"", "Физика", false},
	} {
		if sameSubject(x.a, x.b) != x.want || sameSubject(x.b, x.a) != x.want {
			t.Errorf("%q и %q", x.a, x.b)
		}
	}
}

func TestFilesByCourse(tt *testing.T) {
	t := newFilesTest(tt)
	t.pdf(10, "один", "Физика", "")
	t.pdf(10, "два", "АиСД", "")
	n := func(id int64, q string) int {
		_, r := t.c.do(id, "GET", "/api/files"+q, "")
		return len(r["files"].([]any))
	}
	if n(11, "") != 2 || n(11, "?course=%D0%A4%D0%B8%D0%B7%D0%B8%D0%BA%D0%B0") != 1 || n(11, "?course=x") != 0 || n(12, "?course=%D0%A4%D0%B8%D0%B7%D0%B8%D0%BA%D0%B0") != 0 {
		t.Error("файлы по предмету")
	}
}

// ---------- скриншоты ----------

func TestScreenshots(tt *testing.T) {
	t := newFilesTest(tt)
	f := &fakeAI{reply: "ответ"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 100
	photo := func(from int64, id, caption, album string) string {
		return t.msg(from, tgbotapi.Message{Photo: []tgbotapi.PhotoSize{{FileID: "s"}, {FileID: id}}, Caption: caption, MediaGroupID: album})
	}
	owner := fmt.Sprintf("|%d|", adminID)
	t.want(photo(11, "p0", "", ""), "/support")
	t.msg(11, tgbotapi.Message{Text: "/support"})
	t.want(photo(11, "p1", "не <работает>", "альбом"), "sendPhoto"+owner, "фото p1", "sendMessage"+owner, "не &lt;работает&gt;", "Передал владельцу")
	got := photo(11, "p2", "", "альбом") // второе фото того же сообщения
	t.want(got, "sendPhoto"+owner, "фото p2")
	if strings.Contains(got, "sendMessage|11|") || ticketCount(t.b) != 1 || f.calls != 0 {
		t.Errorf("альбом: %s", got)
	}

	// Владелец отвечает картинкой на картинку, автор — коротко.
	reply := &tgbotapi.Message{From: &tgbotapi.User{ID: 1}, Caption: "🖼 Вопрос №1"}
	t.want(t.msg(adminID, tgbotapi.Message{Photo: []tgbotapi.PhotoSize{{FileID: "o1"}}, ReplyToMessage: reply}), "sendPhoto|11|", "фото o1", "sendMessage|11|", "Скриншот", "Ответ отправлен")
	t.want(t.msg(11, tgbotapi.Message{Text: "Ок", ReplyToMessage: reply}), "sendMessage"+owner, "Ок")

	// Приложение: картинка загружается через чат владельца и там же убирается.
	png := base64.StdEncoding.EncodeToString(testPNG)
	r := t.post(11, "tickets", `{"kind":"support","text":"","photo":"`+png+`"}`, 200)
	if m := r["msgs"].([]any)[0].(map[string]any); m["photo"] != true || r["wait"] != true {
		t.Errorf("из приложения: %v", r)
	}
	t.want(t.take(), "sendPhoto"+owner, "фото загружено", "deleteMessage"+owner, "фото big")
	t.post(11, "tickets/2/reply", `{"photo":"`+base64.StdEncoding.EncodeToString([]byte("<html>"))+`"}`, 400)
	t.post(11, "tickets/2/reply", `{"photo":"###"}`, 400)
	t.post(11, "tickets/2/reply", `{}`, 400)
	big, _ := json.Marshal(append(append([]byte{}, testPNG...), make([]byte, maxPhoto)...))
	t.post(11, "tickets/2/reply", `{"photo":`+string(big)+`}`, 413)
	t.take()
	t.post(10, "tickets/2/reply", `{"photo":"`+png+`"}`, 404)
	t.post(12, "tickets", `{"kind":"support","photo":"`+png+`"}`, 403)
	if got := t.take(); strings.Contains(got, "sendPhoto") {
		t.Errorf("загрузил чужое: %s", got)
	}

	for id, code := range map[int64]int{11: 200, adminID: 200, 10: 404} {
		w := t.raw(id, "/api/tickets/2/photo/0")
		if w.Code != code || code == 200 && (w.Header().Get("Content-Type") != "image/png" || w.Body.String() != string(testPNG)) {
			t.Errorf("картинка для %d: %d %s", id, w.Code, w.Header())
		}
	}
	if w := t.raw(11, "/api/tickets/2/photo/9"); w.Code != 404 {
		t.Errorf("нет такой картинки: %d", w.Code)
	}
}

// ---------- голосование ----------

func TestPolls(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-24 12:00")
	t.post(11, "tickets", `{"kind":"idea","text":"идея от Ани","anon":true}`, 200)
	t.take()
	t.post(11, "tickets/1/publish", `{"text":"тёмная тема"}`, 404)
	t.post(adminID, "tickets/1/publish", `{"text":" "}`, 400)
	r := t.post(adminID, "tickets/1/publish", `{"text":"тёмная <тема>","owner":true}`, 200)
	got := t.take()
	t.want(got, fmt.Sprintf("sendMessage|%d||💡 <b>Идея для бота</b>\n\nтёмная &lt;тема&gt;", groupID), `"callback_data":"v:1"`, "sendMessage|11|", "на голосование группы")
	if r["poll"] != true || strings.Contains(got, "идея от Ани") {
		t.Errorf("публикация: %v %s", r, got)
	}
	t.post(adminID, "tickets/1/publish", `{"text":"ещё раз"}`, 409)

	press := func(from int64) string {
		t.b.handleCallback(context.Background(), &tgbotapi.CallbackQuery{ID: "q", From: &tgbotapi.User{ID: from}, Data: "v:1",
			Message: &tgbotapi.Message{MessageID: 5, Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}}})
		return t.take()
	}
	votes := func() (n int) {
		b, _ := t.b.ticket(1)
		return len(b.Poll.Votes)
	}
	if press(10); votes() != 1 {
		t.Error("голос не учтён")
	}
	if press(12); votes() != 1 {
		t.Error("проголосовал посторонний")
	}
	t.post(12, "polls/1/vote", `{}`, 403)
	if r := t.post(11, "polls/1/vote", `{}`, 200); r["votes"] != 2.0 || r["voted"] != true {
		t.Errorf("голос из приложения: %v", r)
	}
	t.take()
	t.b.refreshPoll(1)
	t.want(t.take(), fmt.Sprintf("editMessageText|%d|", groupID), "Поддержать · 2")
	if press(10); votes() != 1 {
		t.Error("голос не снялся")
	}
	_, p := t.c.do(11, "GET", "/api/polls", "")
	if raw := fmt.Sprint(p); !strings.Contains(raw, "voted:true") || strings.Contains(raw, "Аня") || strings.Contains(raw, "Ани") {
		t.Errorf("список: %s", raw)
	}

	// Сделано — голосование заканчивается, вернули в планы — продолжается, автор удалил — исчезает.
	t.take()
	t.post(adminID, "tickets/1/status", `{"status":"done","owner":true}`, 200)
	t.want(t.take(), "editMessageText", "Сделано, 1 голос")
	t.post(11, "polls/1/vote", `{}`, 404)
	t.post(adminID, "tickets/1/status", `{"status":"plan","owner":true}`, 200)
	t.post(10, "polls/1/vote", `{}`, 200)
	t.take()
	t.post(11, "tickets/1/delete", `{}`, 200)
	t.want(t.take(), "editMessageText", "Голосование закончено, 2 голоса")
	if _, p := t.c.do(11, "GET", "/api/polls", ""); len(p["polls"].([]any)) != 0 {
		t.Error("удалённая идея осталась на голосовании")
	}
	t.post(adminID, "tickets/1/publish", `{"text":"снова"}`, 409)

	// Ночью сообщение ждёт утра; если передумали, группа его не увидит.
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.at("2026-12-24 23:30")
	for range 2 {
		t.post(11, "tickets", `{"kind":"idea","text":"ещё идея"}`, 200)
	}
	t.want(t.press(adminID, "t:g:2"), "Группа увидит такой текст")
	t.want(t.press(adminID, "t:G:2"), "Закончить голосование", "Опубликовано")
	t.press(adminID, "t:G:3")
	t.press(adminID, "t:e:2")
	t.at("2026-12-25 08:30")
	t.take()
	t.b.flushQueued(context.Background())
	if got := t.take(); strings.Contains(got, "v:2") || !strings.Contains(got, `"v:3"`) {
		t.Errorf("утром: %s", got)
	}
	t.b.handleCallback(context.Background(), &tgbotapi.CallbackQuery{ID: "q", From: &tgbotapi.User{ID: 10}, Data: "v:3",
		Message: &tgbotapi.Message{MessageID: 42, Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}}})
	if q, _ := t.b.ticket(3); q.Poll.MsgID != 42 || len(q.Poll.Votes) != 1 {
		t.Errorf("номер сообщения: %+v", q.Poll)
	}
}
