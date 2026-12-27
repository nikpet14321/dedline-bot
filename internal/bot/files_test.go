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

func TestReadCaption(t *testing.T) {
	list := []string{"Алгоритмы и структуры данных", "Физика", "Физическая культура", "Бэкенд-разработка"}
	for in, want := range map[string][2]string{
		"физика":              {"Физика", ""},
		" АиСД ":              {"Алгоритмы и структуры данных", ""},
		"Физика: ДЗ 5":        {"Физика", "ДЗ 5"},
		"бэкенд: лаба 2: код": {"Бэкенд-разработка", "лаба 2: код"},
		"физи":                {"", "физи"}, // подходят два предмета
		"бэк":                 {"", "бэк"},  // слишком коротко, чтобы угадывать
		"Матан: ДЗ 1":         {"", "Матан: ДЗ 1"},
		"":                    {"", ""},
	} {
		if s, title := readCaption(list, in); s != want[0] || title != want[1] {
			t.Errorf("%q → %q, %q", in, s, title)
		}
	}
}

var testPNG = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)

type filesTest struct {
	*testing.T
	b      *Bot
	c      webClient
	calls  []string // метод и главное из запроса
	status map[string]string
	fail   map[string]string // метод → готовый ответ с ошибкой
}

func newFilesTest(t *testing.T) *filesTest {
	b, _, _, c := newWebTest(t)
	ft := &filesTest{T: t, b: b, c: c, status: map[string]string{"10": "member", "11": "administrator", "12": "left"}, fail: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		f := r.Form
		call := strings.Join([]string{method, f.Get("chat_id"), f.Get("document"), f.Get("text"), f.Get("caption"), f.Get("reply_markup"), f.Get("user_id")}, "|")
		if p := f.Get("photo"); p != "" {
			call += "|фото " + p
		} else if r.MultipartForm != nil && len(r.MultipartForm.File["photo"]) > 0 {
			call += "|фото загружено"
		}
		if s := f.Get("sticker"); s != "" {
			call += "|стикер " + s
		}
		if th := f.Get("message_thread_id"); th != "" {
			call += "|тема " + th
		}
		ft.calls = append(ft.calls, call)
		switch {
		case ft.fail[method+" "+f.Get("chat_id")] != "":
			fmt.Fprint(w, ft.fail[method+" "+f.Get("chat_id")])
		case ft.fail[method] != "":
			fmt.Fprint(w, ft.fail[method])
		case method == "getMe":
			fmt.Fprint(w, `{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"t","username":"test_bot"}}`)
		case method == "getChatMember":
			if s := ft.status[f.Get("user_id")]; s != "" {
				fmt.Fprintf(w, `{"ok":true,"result":{"status":%q,"user":{"id":%s,"first_name":"Имя"}}}`, s, f.Get("user_id"))
			} else {
				fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: user not found"}`)
			}
		case method == "sendPhoto":
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":6,"date":0,"chat":{"id":1,"type":"private"},"photo":[{"file_id":"small"},{"file_id":"big"}]}}`)
		case method == "getFile":
			fmt.Fprint(w, `{"ok":true,"result":{"file_id":"big","file_path":"photos/1.jpg"}}`)
		case strings.HasSuffix(r.URL.Path, "/photos/1.jpg"):
			w.Write(testPNG)
		case method == "getChatAdministrators":
			fmt.Fprint(w, `{"ok":true,"result":[{"status":"administrator","user":{"id":77,"first_name":"Олег"}},{"status":"administrator","user":{"id":10,"first_name":"Ира"}},{"status":"administrator","user":{"id":1,"is_bot":true,"first_name":"бот"}}]}`)
		case method == "sendMessage" || method == "sendSticker" || method == "sendDocument" || method == "editMessageText":
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":5,"date":0,"chat":{"id":1,"type":"private"}}}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	api, err := tgbotapi.NewBotAPIWithClient("TOKEN", srv.URL+"/bot%s/%s", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	b.api, b.out, b.polls.off, b.fileBase = api, nil, true, srv.URL+"/file/bot%s/%s"
	b.cfg.Editors = []int64{10, 555} // 10 — староста, 11 — обычный участник, 12 — вышел
	b.store.Update(func(s *storage.State) {
		s.Lessons = map[string]storage.Lesson{
			"1": {UID: "1", Summary: "ЛК Физика", Start: "20261201T090000", End: "20261201T103000"},
			"2": {UID: "2", Summary: "ПР Алгоритмы и структуры данных", Start: "20261201T104000", End: "20261201T121000"},
		}
	})
	return ft
}

// take возвращает запросы к Telegram с прошлого раза.
func (t *filesTest) take() string {
	s := strings.Join(t.calls, "\n")
	t.calls = nil
	return s
}

func (t *filesTest) msg(from int64, m tgbotapi.Message) string {
	m.MessageID, m.From = 1, &tgbotapi.User{ID: from, FirstName: "Аня"}
	if m.Chat == nil {
		m.Chat = &tgbotapi.Chat{ID: from, Type: "private"}
	}
	if strings.HasPrefix(m.Text, "/") {
		m.Entities = []tgbotapi.MessageEntity{{Type: "bot_command", Length: len(strings.Fields(m.Text)[0])}}
	}
	t.b.handleMessage(context.Background(), &m)
	return t.take()
}

func (t *filesTest) pdf(from int64, id, caption, album string) string {
	return t.msg(from, tgbotapi.Message{Caption: caption, MediaGroupID: album,
		Document: &tgbotapi.Document{FileID: "file-" + id, FileUniqueID: id, FileName: id + ".pdf", MimeType: "application/pdf", FileSize: 2048}})
}

func (t *filesTest) press(from int64, data string) string {
	t.b.handleCallback(context.Background(), &tgbotapi.CallbackQuery{ID: "q", From: &tgbotapi.User{ID: from, FirstName: "Аня"}, Data: data,
		Message: &tgbotapi.Message{MessageID: 5, Chat: &tgbotapi.Chat{ID: from, Type: "private"}}})
	return t.take()
}

func (t *filesTest) want(got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("нет %q в:\n%s", p, got)
		}
	}
}

func TestFilesUpload(tt *testing.T) {
	t := newFilesTest(tt)
	t.take()

	// Без предмета бот спрашивает, и до ответа файл никому не виден.
	t.want(t.pdf(10, "лаба", "", ""), "По какому предмету", "f:s:1:"+subjectHash("Физика"), "Алгоритмы и структуры данных", "f:n:1")
	if n := len(t.b.readyFiles()); n != 0 {
		t.Fatalf("черновик виден: %d", n)
	}
	t.want(t.press(11, "f:s:1:"+subjectHash("Физика")), "Это могут только")
	t.want(t.press(10, "f:s:1:"+subjectHash("Физика")), "Сохранено: Физика", "f:a:1", "f:x:1")
	if f := t.b.readyFiles(); len(f) != 1 || f[0].Title != "лаба" || f[0].Author != "Аня" {
		t.Fatalf("файлы: %+v", f)
	}

	t.want(t.pdf(555, "лаба", "", ""), "Такой файл уже есть", "Физика")
	t.want(t.pdf(555, "дз", "АиСД: ДЗ 5", ""), "Сохранено: Алгоритмы и структуры данных", "ДЗ 5")

	// Свой предмет текстом; обычный текст без вопроса бот не трогает.
	if got := t.msg(10, tgbotapi.Message{Text: "привет"}); got != "" {
		t.Errorf("ответил на обычный текст: %s", got)
	}
	t.pdf(10, "эссе", "", "")
	t.want(t.press(10, "f:n:3"), "Напиши название предмета")
	t.want(t.msg(10, tgbotapi.Message{Text: " Философия "}), "Сохранено: Философия")
	t.press(10, "f:n:3")
	t.want(t.msg(10, tgbotapi.Message{Text: "физика"}), "Сохранено: Физика")

	// Неподходящий файл, чужие и группа.
	t.want(t.msg(10, tgbotapi.Message{Document: &tgbotapi.Document{FileID: "x", FileName: "virus.pdf", MimeType: "application/x-msdownload"}}), "не подойдёт")
	t.want(t.pdf(11, "чужой", "Физика", ""), "Файлы добавляют владелец бота, староста и зам", "/files")
	t.want(t.pdf(12, "чужой", "Физика", ""), "Файлы добавляют")
	if got := t.msg(10, tgbotapi.Message{Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}, Document: &tgbotapi.Document{FileID: "g", FileName: "g.pdf"}}); got != "" {
		t.Errorf("в группе файлы не принимаем: %s", got)
	}
	t.fail["getChatMember"] = `{"ok":false,"error_code":500,"description":"Internal"}`
	t.want(t.msg(14, tgbotapi.Message{Text: "/files"}), memberUnknown)
	if n := len(t.b.readyFiles()); n != 3 {
		t.Errorf("файлов %d, а должно быть 3", n)
	}
}

func TestFilesAlbum(tt *testing.T) {
	t := newFilesTest(tt)
	t.want(t.pdf(10, "a", "", "alb"), "По какому предмету")
	if got := t.pdf(10, "b", "", "alb"); strings.Contains(got, "sendMessage") {
		t.Errorf("переспросил про второй файл: %s", got)
	}
	t.want(t.press(10, "f:s:1:"+subjectHash("Физика")), "📄 a", "📄 b")
	t.pdf(10, "c", "", "alb") // пришёл позже остальных
	if f := t.b.readyFiles(); len(f) != 3 || f[0].Subject != "Физика" {
		t.Fatalf("альбом: %+v", f)
	}

	// Группа узнаёт только по кнопке и один раз.
	got := t.press(10, "f:a:1")
	t.want(got, fmt.Sprintf("sendMessage|%d", groupID), "Домашка: Физика", "https://t.me/test_bot?start=f1")
	if got = t.press(10, "f:a:1"); strings.Contains(got, fmt.Sprintf("sendMessage|%d", groupID)) {
		t.Errorf("написал в группу второй раз: %s", got)
	}

	// Ссылка из группы присылает все файлы сообщения, посторонним — нет.
	got = t.msg(11, tgbotapi.Message{Text: "/start f1"})
	t.want(got, "sendDocument|11|file-a", "sendDocument|11|file-b", "sendDocument|11|file-c")
	if got = t.msg(12, tgbotapi.Message{Text: "/start f1"}); strings.Contains(got, "sendDocument") {
		t.Errorf("файл ушёл постороннему: %s", got)
	}
	t.want(t.msg(11, tgbotapi.Message{Text: "/start"}), "Бот дедлайнов")

	// Меню в личке.
	got = t.msg(11, tgbotapi.Message{Text: "/files"})
	t.want(got, "Физика · 3")
	if strings.Contains(got, "Занято") || strings.Contains(got, "PDF") {
		t.Errorf("подсказка про загрузку не тому: %s", got)
	}
	t.want(t.press(11, "f:h:"+subjectHash("Физика")), "f:g:2")
	t.want(t.press(11, "f:g:2"), "sendDocument|11|file-b")
	if got = t.press(12, "f:g:2"); strings.Contains(got, "sendDocument") {
		t.Errorf("файл ушёл постороннему: %s", got)
	}
	t.want(t.press(11, "f:X:1"), "Это могут только")
	t.want(t.press(555, "f:x:1"), "Удалить?")
	t.want(t.press(10, "f:X:1"), "Удалено")
	t.want(t.msg(11, tgbotapi.Message{Text: "/start f1"}), "уже удалили")
	for _, bad := range []string{"f:", "f:g", "f:g:x", "f:s:1", "f:z:1"} {
		t.press(10, bad) // не должно падать
	}
}

func TestFilesQuietHours(tt *testing.T) {
	t := newFilesTest(tt)
	t.b.cfg.QuietFrom, t.b.cfg.QuietTo = 23*60, 8*60
	t.b.clock = func() time.Time { return time.Date(2026, 12, 14, 2, 0, 0, 0, t.b.cfg.Location) }
	t.pdf(10, "a", "Физика", "")
	got := t.press(10, "f:a:1")
	if strings.Contains(got, fmt.Sprintf("sendMessage|%d", groupID)) {
		t.Errorf("написал ночью: %s", got)
	}
	t.b.store.View(func(s *storage.State) {
		if len(s.Queued) != 1 || !strings.Contains(string(s.Queued[0].KB), "start=f1") {
			t.Errorf("не отложил: %+v", s.Queued)
		}
	})
}

func TestWebFiles(tt *testing.T) {
	t := newFilesTest(tt)
	t.pdf(10, "a", "Физика: <b>ДЗ</b>", "")
	t.pdf(10, "черновик", "", "")
	t.take()

	for id, want := range map[int64]string{10: "true true", 11: "true false", 555: "true true", adminID: "true true"} {
		code, r := t.c.do(id, "GET", "/api/files", "")
		files, _ := r["files"].([]any)
		if code != 200 || len(files) != 1 {
			t.Fatalf("%d: %d %v", id, code, r)
		}
		f := files[0].(map[string]any)
		if got := fmt.Sprint(r["member"], " ", f["canDrop"] == true); got != want || f["title"] != "<b>ДЗ</b>" {
			t.Errorf("%d: %s %v", id, got, f)
		}
		for _, k := range []string{"file_id", "fileId", "userId", "user_id"} {
			if _, ok := f[k]; ok {
				t.Errorf("лишнее поле %s", k)
			}
		}
	}
	if code, r := t.c.do(12, "GET", "/api/files", ""); code != 200 || r["member"] != false || len(r["files"].([]any)) != 0 {
		t.Errorf("посторонний: %d %v", code, r)
	}
	t.take()

	if code, _ := t.c.do(11, "POST", "/api/files/1/send", "{}"); code != 200 {
		t.Errorf("отправка: %d", code)
	}
	t.want(t.take(), "sendDocument|11|file-a", "&lt;b&gt;ДЗ&lt;/b&gt;")
	for _, c := range []struct {
		id   int64
		path string
		code int
	}{
		{0, "1/send", 401}, {12, "1/send", 403}, {12, "1/delete", 403}, {11, "1/delete", 403},
		{11, "2/send", 404}, {11, "99/send", 404}, {11, "x/send", 404},
	} {
		if code, r := t.c.do(c.id, "POST", "/api/files/"+c.path, "{}"); code != c.code {
			t.Errorf("%d %s: %d %v", c.id, c.path, code, r)
		}
	}
	if got := t.take(); strings.Contains(got, "sendDocument") {
		t.Errorf("лишняя отправка: %s", got)
	}

	t.fail["sendDocument"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot can't initiate conversation with a user"}`
	if code, r := t.c.do(11, "POST", "/api/files/1/send", "{}"); code != 502 || !strings.Contains(fmt.Sprint(r["error"]), "Старт") {
		t.Errorf("закрытая личка: %d %v", code, r)
	}
	if code, _ := t.c.do(10, "POST", "/api/files/1/delete", "{}"); code != 200 || len(t.b.readyFiles()) != 0 {
		t.Errorf("удаление автором: %d", code)
	}
}

func TestFilesLimits(tt *testing.T) {
	t := newFilesTest(tt)
	send := func(id string, size int) string {
		return t.msg(10, tgbotapi.Message{Caption: "Физика", Document: &tgbotapi.Document{FileID: id, FileUniqueID: id, FileName: id + ".pdf", MimeType: "application/pdf", FileSize: size}})
	}
	t.want(send("big", maxFileSize+1), "слишком большой", "до 15 МБ")
	for i := range 8 { // ровно 120 МБ
		t.want(send(fmt.Sprint("f", i), maxFileSize), "Сохранено")
	}
	t.want(send("last", 1), "не хватает места", "занято 120 МБ из 120 МБ")
	t.want(t.msg(10, tgbotapi.Message{Text: "/files"}), "Занято 120 МБ из 120 МБ")
	if _, r := t.c.do(11, "GET", "/api/files", ""); r["used"] != float64(maxFilesTotal) || r["limit"] != float64(maxFilesTotal) {
		t.Errorf("в приложении: %v из %v", r["used"], r["limit"])
	}
	t.press(10, "f:X:1")
	t.want(send("last", 1), "Сохранено")

	// Брошенная загрузка занимает место только сутки.
	t.press(10, "f:X:2")
	t.msg(10, tgbotapi.Message{Document: &tgbotapi.Document{FileID: "d", FileUniqueID: "d", FileName: "d.pdf", MimeType: "application/pdf", FileSize: maxFileSize}})
	t.want(send("next", maxFileSize), "не хватает места")
	t.b.clock = func() time.Time { return time.Now().Add(25 * time.Hour) }
	t.want(send("next", maxFileSize), "Сохранено")

	for n, want := range map[int64]string{0: "0 КБ", 1: "1 КБ", 180000: "176 КБ", 1 << 20: "1 МБ", 3500000: "3,3 МБ", maxFilesTotal: "120 МБ"} {
		if got := sizeText(n); got != want {
			t.Errorf("%d → %q", n, got)
		}
	}
}

// Участник добавляет в приложении дедлайн только для себя, общий — только староста.
func TestWebPersonalDeadlines(tt *testing.T) {
	t := newFilesTest(tt)
	date := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	body := `{"date":"` + date + `","clock":"18:30","name":"Реферат"}`
	shared := strings.Replace(body, "{", `{"shared":true,`, 1)
	if code, _ := t.c.do(12, "POST", "/api/deadlines", body); code != 403 {
		t.Errorf("посторонний добавил: %d", code)
	}
	if code, _ := t.c.do(11, "POST", "/api/deadlines", shared); code != 403 {
		t.Errorf("участник добавил общий: %d", code)
	}
	t.take()
	if code, d := t.c.do(11, "POST", "/api/deadlines", body); code != 200 || d["canEdit"] != true || d["personal"] != true || d["noDM"] != nil {
		t.Fatalf("участник не добавил: %d %v", code, d)
	}
	if got := t.take(); strings.Contains(got, fmt.Sprint(groupID)) {
		t.Errorf("личное ушло в группу: %s", got)
	}
	count := func(id int64) int {
		_, r := t.c.do(id, "GET", "/api/state", "")
		return len(r["deadlines"].([]any))
	}
	for id, want := range map[int64]int{11: 1, 10: 0, 12: 0, 555: 0, adminID: 0} {
		if got := count(id); got != want {
			t.Errorf("%d видит %d", id, got)
		}
	}
	for _, id := range []int64{10, 12, adminID} {
		if code, _ := t.c.do(id, "POST", "/api/deadlines/1", body); code != 404 {
			t.Errorf("%d изменил чужой: %d", id, code)
		}
		if code, _ := t.c.do(id, "POST", "/api/deadlines/1/delete", "{}"); code != 404 {
			t.Errorf("%d удалил чужой: %d", id, code)
		}
	}
	if code, _ := t.c.do(11, "POST", "/api/deadlines/1/delete", "{}"); code != 200 || count(11) != 0 {
		t.Errorf("хозяин не удалил: %d", code)
	}

	t.take()
	if code, d := t.c.do(10, "POST", "/api/deadlines", shared); code != 200 || d["personal"] != nil {
		t.Fatalf("староста не добавил общий: %d %v", code, d)
	}
	t.want(t.take(), fmt.Sprintf("sendMessage|%d", groupID))
	if count(12) != 1 {
		t.Error("общий видят все")
	}
	if code, _ := t.c.do(11, "POST", "/api/deadlines/2/delete", "{}"); code != 403 {
		t.Errorf("участник удалил общий: %d", code)
	}

	t.fail["sendChatAction"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot can't initiate conversation with a user"}`
	if code, d := t.c.do(11, "POST", "/api/deadlines", body); code != 200 || d["noDM"] != true {
		t.Errorf("закрытая личка: %d %v", code, d)
	}
}
