package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/ai"
	"dedline-bot/internal/storage"
)

// fakeAI отвечает готовым текстом и запоминает, что ему прислали.
type fakeAI struct {
	reply string
	err   error
	got   []ai.Message
	calls int
	hook  func()
}

func (f *fakeAI) Answer(_ context.Context, msgs []ai.Message) (string, error) {
	f.got = msgs
	f.calls++
	if f.hook != nil {
		f.hook()
	}
	return f.reply, f.err
}

func ticketCount(b *Bot) (n int) {
	b.store.View(func(s *storage.State) { n = len(s.Tickets) })
	return n
}

func TestSupportWithAI(tt *testing.T) {
	t := newFilesTest(tt)
	f := &fakeAI{reply: "Нажми <Старт>"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 6 // считается каждое обращение, и неудачное тоже
	ctx := context.Background()
	ann := &tgbotapi.User{ID: 11, FirstName: "Аня", UserName: "anya"}

	q, err := t.b.openTicket(ctx, kindSupport, ann, true, said{text: "не приходят напоминания"})
	if err != nil || q.Author != "Аня" { // анонимными бывают только идеи
		t.Fatalf("%+v %v", q, err)
	}
	t.take()
	if q, err = t.b.answerTicket(ctx, q.ID); err != nil || q.Msgs[1].Text != "Нажми <Старт>" || q.Wait {
		t.Fatalf("ответ ИИ: %+v %v", q, err)
	}
	if got := t.take(); got != "" {
		t.Errorf("владельца побеспокоили зря: %s", got)
	}
	if sent := fmt.Sprint(f.got); strings.Contains(sent, "Аня") || strings.Contains(sent, "anya") || !strings.Contains(sent, "не приходят") || !strings.Contains(sent, "/files") {
		t.Errorf("запрос к ИИ: %s", sent)
	}
	t.want(answerScreen(q).text, "Нажми &lt;Старт&gt;", "может ошибаться")

	// Не знает — вопрос уходит владельцу, дальше ИИ молчит.
	f.reply = "Хм. " + needHumanToken
	if _, err = t.b.userReply(ctx, 11, q.ID, said{text: "не помогло"}); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 2 { // система и первый вопрос; новое ещё не отправляли
		t.Errorf("сообщений %d", len(f.got))
	}
	q, _ = t.b.answerTicket(ctx, q.ID)
	if !q.Wait || !q.Human || strings.Contains(fmt.Sprint(q.Msgs), needHumanToken) || len(f.got) != 4 {
		t.Errorf("не передал: %+v", q)
	}
	t.want(t.take(), fmt.Sprintf("sendMessage|%d", adminID), "Вопрос №1", "Аня", "ИИ не знает ответа", "не помогло", "t:r:1")
	calls := f.calls
	if _, err = t.b.userReply(ctx, 11, q.ID, said{text: "ещё деталь"}); err != nil {
		t.Fatal(err)
	}
	t.b.answerTicket(ctx, q.ID)
	if f.calls != calls {
		t.Error("ИИ ответил вместо владельца")
	}
	t.want(t.take(), "Автор дописал", "ещё деталь")

	// Ошибка, дневной лимит и просьба позвать человека, пока ИИ думает.
	f.reply, f.err = "", errors.New("сеть")
	q, _ = t.b.openTicket(ctx, kindSupport, ann, false, said{text: "вопрос два"})
	q, _ = t.b.answerTicket(ctx, q.ID)
	t.want(t.take(), "ИИ не ответил")
	f.reply, f.err = "ответ", nil
	q, _ = t.b.openTicket(ctx, kindSupport, ann, false, said{text: "вопрос три"})
	if _, err := t.b.userReply(ctx, 11, q.ID, said{text: "ау-ау"}); err == nil || !strings.Contains(err.Error(), "Подожди") {
		t.Errorf("пока думает: %v", err)
	}
	f.hook = func() {
		t.b.callHuman(ctx, q.ID, func(t *storage.Ticket) bool { return t.UserID == 11 }, "просит")
	}
	got, _ := t.b.answerTicket(ctx, q.ID)
	if len(got.Msgs) != 1 || !got.Wait {
		t.Errorf("ИИ ответил после вызова человека: %+v", got)
	}
	f.hook = nil
	for range 2 {
		q, _ = t.b.openTicket(ctx, kindSupport, ann, false, said{text: "ещё вопрос"})
		t.b.answerTicket(ctx, q.ID)
	}
	t.take()
	calls = f.calls
	q, _ = t.b.openTicket(ctx, kindSupport, ann, false, said{text: "сверх лимита"})
	t.b.answerTicket(ctx, q.ID)
	t.want(t.take(), "Дневной лимит")
	if f.calls != calls {
		t.Error("лимит не сработал")
	}

	// После перезапуска брошенный вопрос уходит владельцу.
	q, _ = t.b.openTicket(ctx, kindSupport, ann, false, said{text: "упавший вопрос"})
	t.b.recoverTickets(ctx)
	t.want(t.take(), "упавший вопрос", "перезапустился")
	if q, _ = t.b.ticket(q.ID); !q.Wait {
		t.Error("не передал после перезапуска")
	}
}

func TestSupportChat(tt *testing.T) {
	t := newFilesTest(tt)
	text := func(from int64, s string) string { return t.msg(from, tgbotapi.Message{Text: s}) }

	// Без ИИ вопрос сразу у владельца. Обычный текст без команды бот не трогает.
	t.want(text(11, "/support"), "Поддержка", "Ответит владелец бота", "t:x")
	t.want(text(11, "ок"), "чуть подробнее")
	t.want(t.msg(11, tgbotapi.Message{Voice: &tgbotapi.Voice{FileID: "v"}}), "текст, скриншот или стикер")
	t.want(text(11, "где <файлы>?"), fmt.Sprintf("sendMessage|%d", adminID), "где &lt;файлы&gt;?", "sendMessage|11", "Вопрос №1</b> передал")
	if got := text(11, "просто текст"); got != "" {
		t.Errorf("ответил на обычный текст: %s", got)
	}
	text(11, "/support")
	text(11, "/today") // другая команда отменяет ввод
	if text(11, "просто текст"); ticketCount(t.b) != 1 {
		t.Error("ввод не отменился")
	}
	t.want(text(12, "/support помогите"), notMember)
	t.want(t.msg(11, tgbotapi.Message{Text: "/support секрет", Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}}), "Напиши мне в личку команду /support")
	if ticketCount(t.b) != 1 {
		t.Error("обращение из группы или от постороннего")
	}

	// Владелец отвечает на сообщение бота, автор — на ответ. Чужому номер не поможет.
	reply := func(from int64, to, s string) string {
		return t.msg(from, tgbotapi.Message{Text: s, ReplyToMessage: &tgbotapi.Message{Text: to, From: &tgbotapi.User{ID: 1, IsBot: true}}})
	}
	t.want(reply(adminID, "🛟 Вопрос №1 · Аня", "в /files"), "sendMessage|11", "ответ владельца бота\n\nв /files", "Ответ отправлен автору")
	t.want(reply(11, "💬 Вопрос №1 · ответ владельца бота", "спасибо!"), fmt.Sprintf("sendMessage|%d", adminID), "спасибо!")
	t.want(reply(10, "🛟 Вопрос №1 · Аня", "я чужой"), "Такого обращения нет")
	for _, data := range []string{"t:r:1", "t:h:1", "t:c:1", "t:o:1"} {
		t.want(t.press(10, data), "answerCallbackQuery")
	}
	if got := t.press(10, "t:l"); strings.Contains(got, "Ждут тебя") {
		t.Errorf("список обращений увидел не владелец: %s", got)
	}
	q, _ := t.b.ticket(1)
	if len(q.Msgs) != 3 || q.Status != "" || !q.Wait {
		t.Errorf("чужой изменил вопрос: %+v", q)
	}
	t.want(t.press(adminID, "t:l"), "Ждут тебя: 1", "t:o:1")
	t.want(t.press(adminID, "t:r:1"), "напиши ответ")
	t.want(text(adminID, "обращайся"), "sendMessage|11", "обращайся")
	t.press(11, "t:c:1")
	if q, _ = t.b.ticket(1); q.Status != "closed" {
		t.Error("автор не закрыл вопрос")
	}

	// Идея: анонимность включается кнопкой, имени нет ни у владельца, ни в хранилище.
	t.press(11, "t:i")
	t.want(t.press(11, "t:a"), "Имя бот ему не покажет", "Отправить с именем")
	got := text(11, "тёмная тема")
	t.want(got, "Идея №1</b> · аноним", "t:p:2", "Имя я ему не показал")
	if strings.Contains(got, "Аня") {
		t.Errorf("имя утекло: %s", got)
	}
	if q, _ = t.b.ticket(2); q.Author != "" {
		t.Errorf("имя сохранено: %+v", q)
	}
	t.want(t.press(adminID, "t:p:2"), "sendMessage|11", "Идея №1</b>: в планах", "тёмная тема")
	if got = t.press(adminID, "t:p:2"); strings.Contains(got, "sendMessage|11") {
		t.Error("второй раз о том же статусе")
	}
	if t.press(11, "t:d:2"); true {
		if q, _ = t.b.ticket(2); q.Status != "plan" {
			t.Error("автор сам поменял статус идеи")
		}
	}

	// Личка закрыта — ответ ждёт в приложении.
	t.fail["sendMessage"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`
	if q, delivered, err := t.b.ownerReply(2, said{text: "сделаю"}); err != nil || delivered || !q.Unread {
		t.Errorf("%+v %v %v", q, delivered, err)
	}
	delete(t.fail, "sendMessage")

	// Обращения не попадают в ленту.
	t.b.store.View(func(s *storage.State) {
		if len(s.Feed) != 0 {
			t.Errorf("лента: %+v", s.Feed)
		}
	})
	for _, bad := range []string{"t:", "t:r", "t:r:x", "t:p:1", "t:c:2", "t:o:99", "t:zz:1", "t:a"} {
		t.press(11, bad) // не должно падать
		t.press(adminID, bad)
	}
}

// Автор удаляет обращение у себя, владелец убирает в архив; переписка остаётся у владельца.
func TestTicketArchive(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	t.msg(11, tgbotapi.Message{Text: "/support вопрос один"})
	t.msg(11, tgbotapi.Message{Text: "/idea идея один"})
	t.want(t.msg(11, tgbotapi.Message{Text: "/support вопрос два"}), "Вопрос №2")
	reply := func(from int64, to, s string) string {
		return t.msg(from, tgbotapi.Message{Text: s, ReplyToMessage: &tgbotapi.Message{Text: to, From: &tgbotapi.User{ID: 1, IsBot: true}}})
	}
	// Номера у вопросов и идей совпадают, ответ попадает куда надо.
	t.want(reply(adminID, "💡 Идея №1 · Аня", "хорошая"), "Идея №1</b> · ответ", "хорошая")
	t.want(reply(adminID, "💡 Идея №2 · Аня", "мимо"), "Такого обращения нет")
	if q, _ := t.b.ticket(1); len(q.Msgs) != 1 || q.Num != 1 {
		t.Errorf("ответ ушёл в вопрос: %+v", q)
	}

	// Чужие и автор не управляют архивом, чужой не удаляет.
	for _, data := range []string{"t:v:1", "t:u:1", "t:k"} {
		t.press(11, data)
	}
	t.want(t.press(10, "t:z:1"), "Такого обращения нет")
	t.want(t.press(10, "t:y:1"), "Такого обращения нет")
	t.want(t.press(adminID, "t:y:1"), "Такого обращения нет")
	if q, _ := t.b.ticket(1); q.Archived || q.Deleted || !q.Wait {
		t.Errorf("чужой изменил: %+v", q)
	}

	// Автор удалил: у него нет, у владельца в архиве.
	t.want(t.press(11, "t:z:1"), "Удалить: <b>Вопрос №1", "останется в архиве", "t:y:1")
	t.want(t.press(11, "t:y:1"), "Обращение удалено")
	q, _ := t.b.ticket(1)
	if !q.Archived || !q.Deleted || q.Wait || len(q.Msgs) != 1 {
		t.Errorf("удаление: %+v", q)
	}
	t.want(reply(11, "💬 Вопрос №1 · ответ", "ау-ау"), "Такого обращения нет")
	t.want(reply(adminID, "🛟 Вопрос №1 · Аня", "ау-ау"), "Автор удалил")
	t.want(t.press(11, "t:h:1"), "Такого обращения нет")
	t.want(t.press(adminID, "t:l"), "Ждут тебя: 1", "Архив: 1")
	t.want(t.press(adminID, "t:k"), "Архив обращений", "t:o:1")
	t.want(t.press(adminID, "t:o:1"), "вопрос один", "удалено автором", "t:u:1")

	// Удалённая идея остаётся владельцу, но автору о ней больше не пишем.
	t.press(11, "t:y:2")
	t.press(adminID, "t:u:2")
	if got := t.press(adminID, "t:d:2"); strings.Contains(got, "sendMessage|11") {
		t.Errorf("написал автору удалённой идеи: %s", got)
	}

	// Владелец убрал в архив: у автора всё на месте, новое сообщение возвращает вопрос.
	t.want(t.press(adminID, "t:v:3"), "в архиве", "t:u:3")
	if q, _ = t.b.ticket(3); !q.Archived || q.Wait || q.Status != "closed" {
		t.Errorf("архив: %+v", q)
	}
	t.msg(11, tgbotapi.Message{Text: "/today"})
	if _, err := t.b.userReply(ctx, 11, 3, said{text: "ещё вопрос"}); err != nil {
		t.Fatal(err)
	}
	if q, _ = t.b.ticket(3); q.Archived || q.Status != "" {
		t.Errorf("не вернулся: %+v", q)
	}

	// То же через приложение.
	do := func(id int64, path string, want int) map[string]any {
		t.Helper()
		code, r := t.c.do(id, "POST", "/api/tickets/"+path, `{"owner":true}`)
		if code != want {
			t.Errorf("%d %s: %d %v", id, path, code, r)
		}
		return r
	}
	do(11, "3/archive", 404)
	do(11, "3/restore", 404)
	do(10, "3/delete", 404)
	do(adminID, "3/delete", 404)
	if r := do(adminID, "3/archive", 200); r["archived"] != true {
		t.Errorf("архив: %v", r)
	}
	_, r := t.c.do(11, "GET", "/api/tickets", "")
	if mine := r["mine"].([]any); len(mine) != 1 || mine[0].(map[string]any)["archived"] != nil {
		t.Errorf("автор видит: %v", mine)
	}
	if r := do(adminID, "3/restore", 200); r["archived"] != nil {
		t.Errorf("возврат: %v", r)
	}
	do(11, "3/delete", 200)
	do(11, "3/delete", 404)
	_, r = t.c.do(11, "GET", "/api/tickets", "")
	_, o := t.c.do(adminID, "GET", "/api/tickets", "")
	if len(r["mine"].([]any)) != 0 || len(o["all"].([]any)) != 3 {
		t.Errorf("после удаления: %v %v", r, o)
	}
}

// Ответ ИИ, который пришёл после удаления вопроса, никому не нужен.
func TestDeleteWhileAIThinks(tt *testing.T) {
	t := newFilesTest(tt)
	f := &fakeAI{reply: "ответ"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 10
	q, _ := t.b.openTicket(context.Background(), kindSupport, &tgbotapi.User{ID: 11, FirstName: "Аня"}, false, said{text: "вопрос"})
	f.hook = func() { t.b.deleteTicket(q.ID, 11) }
	t.take()
	t.b.finishAnswer(context.Background(), &tgbotapi.Message{From: &tgbotapi.User{ID: 11}, Chat: &tgbotapi.Chat{ID: 11, Type: "private"}}, q.ID)
	if got := t.take(); got != "" {
		t.Errorf("написал: %s", got)
	}
	if q, _ = t.b.ticket(q.ID); len(q.Msgs) != 1 || !q.Deleted || q.Wait {
		t.Errorf("%+v", q)
	}
}

// Ответ ИИ в личке приходит из отдельной горутины и не держит бота.
func TestSupportChatAI(tt *testing.T) {
	t := newFilesTest(tt)
	free, done := make(chan bool), make(chan bool)
	t.b.ai, t.b.cfg.AIDailyLimit = &fakeAI{reply: "ответ", hook: func() { <-free; close(done) }}, 10
	t.want(t.msg(11, tgbotapi.Message{Text: "/support"}), "внешнему сервису")
	t.b.out = func(int64, string, *tgbotapi.InlineKeyboardMarkup) {}
	t.msg(11, tgbotapi.Message{Text: "как добавить дедлайн?"})
	close(free)
	<-done
	for i := 0; ; i++ {
		if q, _ := t.b.ticket(1); len(q.Msgs) == 2 && !q.Unread {
			break
		} else if i > 200 {
			t.Fatalf("нет ответа: %+v", q)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTicketLimits(tt *testing.T) {
	t := newFilesTest(tt)
	ctx, ann := context.Background(), &tgbotapi.User{ID: 11, FirstName: "Аня"}
	if _, err := t.b.openTicket(ctx, kindIdea, ann, false, said{text: strings.Repeat("я", maxTicketText+1)}); err == nil {
		t.Error("слишком длинное принято")
	}
	for range maxUserPerDay {
		if _, err := t.b.openTicket(ctx, kindIdea, ann, false, said{text: "идея"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := t.b.openTicket(ctx, kindIdea, ann, false, said{text: "идея"}); err != errTooManyMsgs {
		t.Errorf("лимит: %v", err)
	}
	t.b.clock = func() time.Time { return time.Now().Add(25 * time.Hour) }
	if _, err := t.b.openTicket(ctx, kindIdea, ann, false, said{text: "идея"}); err != nil {
		t.Errorf("на следующий день: %v", err)
	}

	// Удаляются только самые старые законченные.
	var list []*storage.Ticket
	for i := range ticketKeep + 2 {
		list = append(list, &storage.Ticket{ID: i, Kind: kindIdea, Status: "new", Wait: true})
	}
	if n := len(trimTickets(append([]*storage.Ticket(nil), list...))); n != ticketKeep+2 {
		t.Errorf("удалил незаконченные: %d", n)
	}
	list[3].Wait, list[3].Status = false, "done"
	list[5].Wait, list[5].Status = false, "no"
	list[7].Wait, list[7].Status = false, "done"
	out := trimTickets(list)
	if len(out) != ticketKeep || out[3].ID != 4 || out[4].ID != 6 || out[5].ID != 7 {
		t.Errorf("осталось %d: %d %d %d", len(out), out[3].ID, out[4].ID, out[5].ID)
	}
}

func TestWebTickets(tt *testing.T) {
	t := newFilesTest(tt)
	t.b.ai, t.b.cfg.AIDailyLimit = &fakeAI{reply: "ответ"}, 10
	post := func(id int64, path, body string, want int) map[string]any {
		t.Helper()
		code, r := t.c.do(id, "POST", "/api/tickets"+path, body)
		if code != want {
			t.Errorf("%d %s: %d %v", id, path, code, r)
		}
		return r
	}
	list := func(id int64, key string) []any {
		_, r := t.c.do(id, "GET", "/api/tickets", "")
		return r[key].([]any)
	}
	post(0, "", `{}`, 401)
	post(12, "", `{"kind":"support","text":"вопрос"}`, 403)
	post(11, "", `{"kind":"x","text":"вопрос"}`, 400)
	post(11, "", `{"kind":"support","text":" "}`, 400)
	q := post(11, "", `{"kind":"support","text":"вопрос"}`, 200)
	if len(q["msgs"].([]any)) != 2 || q["mine"] != true {
		t.Errorf("вопрос: %v", q)
	}
	post(11, "", `{"kind":"idea","text":"идея","anon":true}`, 200)

	// Каждый видит своё; владелец — всё, но автора анонимной идеи не узнает.
	if len(list(11, "mine")) != 2 || len(list(11, "all")) != 0 || len(list(10, "mine")) != 0 || len(list(10, "all")) != 0 || len(list(adminID, "all")) != 2 {
		t.Error("видимость обращений")
	}
	raw, _ := json.Marshal(list(adminID, "all")[0])
	if s := string(raw); strings.Contains(s, "Аня") || strings.Contains(s, ":11,") || strings.Contains(s, "user") && strings.Contains(s, "user_id") {
		t.Errorf("анонимная идея: %s", s)
	}
	post(adminID, "", `{"kind":"idea","text":"своя","anon":true}`, 200)
	if list(adminID, "all")[0].(map[string]any)["mine"] != false {
		t.Error("пометка раскрывает автора")
	}

	// Пока ничего не изменилось, на вопрос «есть новое?» ответ короткий. Чужие обращения версию не меняют.
	rev := func(id int64) string {
		_, r := t.c.do(id, "GET", "/api/tickets", "")
		return r["rev"].(string)
	}
	same := func(id int64, rev string) bool {
		_, r := t.c.do(id, "GET", "/api/tickets?rev="+rev, "")
		return r["same"] == true && r["mine"] == nil
	}
	ann, owner, other := rev(11), rev(adminID), rev(10)
	if !same(11, ann) || !same(adminID, owner) || !same(10, other) {
		t.Error("версия меняется сама")
	}
	post(11, "/2/reply", `{"text":"дополняю"}`, 200)
	if same(11, ann) || same(adminID, owner) || !same(10, other) {
		t.Error("версия после сообщения")
	}
	ann = rev(11)
	post(11, "/1/seen", `{}`, 200)
	if same(11, ann) {
		t.Error("версия после прочтения")
	}
	t.b.store.Update(func(s *storage.State) { findTicket(s, 1).Unread = true })

	for _, do := range []string{"reply", "human", "status"} {
		post(10, "/1/"+do, `{"text":"чужой","status":"closed"}`, 404)
	}
	post(10, "/1/reply", `{"text":"чужой","owner":true}`, 404)
	post(11, "/2/status", `{"status":"done"}`, 400)
	post(11, "/1/zzz", `{}`, 404)
	post(11, "/x/reply", `{}`, 400)

	state := func(id int64) (any, any) {
		_, r := t.c.do(id, "GET", "/api/state", "")
		return r["unread"], r["inbox"]
	}
	if u, in := state(11); u != 1.0 || in != 0.0 {
		t.Errorf("автору: %v %v", u, in)
	}
	post(10, "/1/seen", `{}`, 404)
	if u, _ := state(11); u != 1.0 {
		t.Error("чужой отметил прочитанным")
	}
	post(11, "/1/seen", `{}`, 200)
	if u, _ := state(11); u != 0.0 {
		t.Error("не отметилось прочитанным")
	}
	if _, in := state(adminID); in != 2.0 {
		t.Errorf("владельцу: %v", in)
	}
	post(11, "/1/human", `{}`, 200)
	post(11, "/1/human", `{}`, 409)
	if r := post(adminID, "/1/reply", `{"text":"держи","owner":true}`, 200); r["wait"] != nil || r["noDM"] != nil {
		t.Errorf("ответ владельца: %v", r)
	}
	t.want(t.take(), "sendMessage|11", "держи")
	post(adminID, "/2/status", `{"status":"closed","owner":true}`, 400)
	if r := post(adminID, "/2/status", `{"status":"done","owner":true}`, 200); r["status"] != "done" {
		t.Errorf("статус: %v", r)
	}
	post(11, "/1/status", `{"status":"closed"}`, 200)
}
