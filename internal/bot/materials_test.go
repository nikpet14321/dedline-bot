package bot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestDocType(t *testing.T) {
	const ooxml = "application/vnd.openxmlformats-officedocument."
	for in, want := range map[[2]string]string{
		{"a.pdf", "application/pdf"}:                                   typePDF,
		{"a.PDF", ""}:                                                  typePDF,
		{"a.docx", ooxml + "wordprocessingml.document"}:                typeWord,
		{"a.docx", "application/zip"}:                                  typeWord,
		{"a.doc", "application/msword"}:                                typeWord,
		{"a.pptx", ooxml + "presentationml.presentation"}:              typeSlides,
		{"a.ppt", "application/octet-stream"}:                          typeSlides,
		{"a.jpg", "image/jpeg"}:                                        typePhoto,
		{"a.docx", "application/x-msdownload"}:                         "",
		{"a.docm", "application/vnd.ms-word.document.macroEnabled.12"}: "",
		{"a.zip", "application/zip"}:                                   "",
		{"a.exe", ""}:                                                  "",
		{"a.gif", "image/gif"}:                                         "",
	} {
		if got := docType(&tgbotapi.Document{FileName: in[0], MimeType: in[1]}); got != want {
			t.Errorf("%v → %q, а нужно %q", in, got, want)
		}
	}
}

func TestGuessExam(t *testing.T) {
	for in, want := range map[string]string{
		"Физика: билеты": "t", "Вопросы к экзамену": "q", "вопросы к зачёту": "q", "Конспект к ЭКЗАМЕНУ": "n",
		"Вопросы к лабе 3": "", "конспект": "", "ДЗ 5": "", "абилет": "",
	} {
		if got := guessExam(in); got != want {
			t.Errorf("%q → %q, а нужно %q", in, got, want)
		}
	}
}

func (t *filesTest) photo(from int64, id, caption, album string) string {
	return t.msg(from, tgbotapi.Message{Caption: caption, MediaGroupID: album,
		Photo: []tgbotapi.PhotoSize{{FileID: "small", FileUniqueID: "s" + id, FileSize: 10}, {FileID: "photo-" + id, FileUniqueID: id, FileSize: 4096}}})
}

func TestFilePhotosAndWord(tt *testing.T) {
	t := newFilesTest(tt)
	t.want(t.photo(10, "a", "Физика: ДЗ 5", "alb"), "Сохранено: Физика", "ДЗ 5")
	t.photo(10, "b", "", "alb")
	t.want(t.photo(10, "c", "", ""), "По какому предмету", "Фото от ")
	files := t.b.readyFiles()
	if len(files) != 2 || files[0].Title != "ДЗ 5 (2)" || files[0].Type != typePhoto || files[1].FileID != "photo-a" || files[1].Size != 4096 {
		t.Fatalf("фото: %+v", files)
	}
	// Фото отправляется как фото, документ — как документ.
	t.want(t.press(10, "f:g:1"), "sendPhoto|10", "фото photo-a")
	t.want(t.msg(10, tgbotapi.Message{Caption: "Физика", Document: &tgbotapi.Document{FileID: "w", FileUniqueID: "w", FileName: "отчёт.docx", FileSize: 9}}), "Сохранено: Физика", "📝 отчёт")
	t.want(t.press(10, "f:g:4"), "sendDocument|10|w")
	t.want(t.msg(10, tgbotapi.Message{Document: &tgbotapi.Document{FileID: "x", FileName: "x.pptx", FileSize: maxFileSize + 1}}), "слишком большой")
	if got := t.photo(11, "z", "", ""); strings.Contains(got, "По какому") {
		t.Errorf("участник добавил фото: %s", got)
	}
}

func (t *filesTest) exam(day time.Time) {
	t.b.store.Update(func(s *storage.State) {
		s.Lessons["ex"] = storage.Lesson{UID: "ex", Category: "Э", Summary: "Э Физика", Start: day.Format("20060102") + "T090000", End: day.Format("20060102") + "T103000"}
	})
}

func TestExamMaterials(tt *testing.T) {
	t := newFilesTest(tt)
	t.exam(t.b.now().AddDate(0, 0, 3))
	t.pdf(10, "a", "Физика: ДЗ 1", "")
	if got := t.msg(11, tgbotapi.Message{Text: "/exams"}); strings.Contains(got, "start=exam") {
		t.Errorf("кнопка без материалов: %s", got)
	}
	t.want(t.pdf(10, "b", "Физика: билеты", ""), "К экзамену: билеты", "f:t:2")
	t.want(t.msg(11, tgbotapi.Message{Text: "/exams"}), "start=exam")
	t.want(t.msg(11, tgbotapi.Message{Text: "/start exam"}), "Физика · 1", "f:m:"+subjectHash("Физика"))
	if got := t.msg(12, tgbotapi.Message{Text: "/start exam"}); strings.Contains(got, "Физика") {
		t.Errorf("постороннему: %s", got)
	}
	got := t.press(11, "f:m:"+subjectHash("Физика"))
	t.want(got, "Билеты · билеты", "f:g:2")
	if strings.Contains(got, "f:g:1") {
		t.Errorf("домашка среди материалов: %s", got)
	}

	// Пометку ставят только те, кто добавляет файлы.
	t.want(t.press(11, "f:T:1:q"), "Это могут только")
	t.want(t.press(10, "f:t:1"), "f:T:1:q", "f:T:1:n")
	t.want(t.press(10, "f:T:1:q"), "К экзамену: вопросы")
	t.want(t.press(10, "f:T:1:zzz"), "Не получилось")
	if code, _ := t.c.do(11, "POST", "/api/files/1/exam", `{"exam":"n"}`); code != 403 {
		t.Errorf("участник поменял: %d", code)
	}
	if code, _ := t.c.do(10, "POST", "/api/files/1/exam", `{"exam":"zzz"}`); code != 400 {
		t.Errorf("непонятный вид: %d", code)
	}
	if code, r := t.c.do(10, "POST", "/api/files/1/exam", `{"exam":"n"}`); code != 200 || r["exam"] != "n" {
		t.Errorf("не поменял: %d %v", code, r)
	}
	if _, r := t.c.do(11, "GET", "/api/files", ""); fmt.Sprint(r["exams"]) != "map[Физика:2]" {
		t.Errorf("счётчик: %v", r["exams"])
	}
	t.want(t.press(10, "f:T:1:"), "📚 Домашка")
	t.want(t.press(10, "f:a:2"), "К экзамену: Физика")
}

func TestNewSemester(tt *testing.T) {
	t := newFilesTest(tt)
	now := t.b.now()
	t.pdf(10, "a", "Физика: ДЗ 1", "")
	t.pdf(10, "draft", "", "")
	day := 24 * time.Hour
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines = map[string]*storage.Deadline{
			"5":  {ID: 5, Name: "прошёл", Kind: "due", Course: "Физика", Time: now.Add(-day).Unix()},
			"6":  {ID: 6, Name: "впереди", Kind: "due", Course: "Физика", Time: now.Add(day).Unix()},
			"m1": {ID: -1, Name: "общий", Kind: manualKind, Time: now.Add(-day).Unix()},
		}
		s.Personal = map[string]*storage.Deadline{"m2": {ID: -2, Name: "личный", Kind: personalKind, OwnerID: 11, Time: now.Add(-day).Unix()}}
		s.KeepPast(storage.Deadline{ID: 4, Name: "давно", Time: now.Add(-60 * day).Unix()})
	})
	for _, id := range []int64{10, 11, 12} {
		if code, _ := t.c.do(id, "POST", "/api/semesters", `{"title":"x"}`); code != 403 {
			t.Errorf("%d убрал семестр: %d", id, code)
		}
	}
	if code, _ := t.c.do(12, "GET", "/api/semesters", ""); code != 403 {
		t.Errorf("посторонний видит архив: %d", code)
	}
	if _, r := t.c.do(11, "GET", "/api/semesters", ""); r["next"] != nil {
		t.Errorf("участнику лишнее: %v", r)
	}
	if _, r := t.c.do(adminID, "GET", "/api/semesters", ""); r["next"].(map[string]any)["files"] != 1.0 || r["next"].(map[string]any)["deadlines"] != 3.0 {
		t.Errorf("что уйдёт: %v", r["next"])
	}
	if code, _ := t.c.do(adminID, "POST", "/api/semesters", `{"title":" "}`); code != 400 {
		t.Errorf("без названия: %d", code)
	}
	code, r := t.c.do(adminID, "POST", "/api/semesters", `{"title":"Осень"}`)
	if code != 200 || len(r["list"].([]any)) != 1 {
		t.Fatalf("не убрал: %d %v", code, r)
	}
	if strings.Contains(fmt.Sprint(r), "личный") || strings.Contains(fmt.Sprint(r), "file-a") {
		t.Errorf("лишнее в архиве: %v", r)
	}
	t.b.store.View(func(s *storage.State) {
		if len(s.Files) != 1 || s.Files[0].Subject != "" || len(s.Deadlines) != 1 || s.Deadlines["6"] == nil || len(s.Personal) != 1 || len(s.Past) != 0 {
			t.Errorf("осталось: %+v %+v %+v", s.Files, s.Deadlines, s.Past)
		}
	})
	if code, _ := t.c.do(adminID, "POST", "/api/semesters", `{"title":"Осень"}`); code != 409 {
		t.Errorf("пустой архив: %d", code)
	}

	// Из архива скачивают, в том числе по старой ссылке, но не удаляют.
	t.take()
	t.want(t.msg(11, tgbotapi.Message{Text: "/start f1"}), "sendDocument|11|file-a")
	if code, _ := t.c.do(11, "POST", "/api/files/1/send", "{}"); code != 200 {
		t.Errorf("не скачался: %d", code)
	}
	if code, _ := t.c.do(12, "POST", "/api/files/1/send", "{}"); code != 403 {
		t.Errorf("постороннему: %d", code)
	}
	if code, _ := t.c.do(10, "POST", "/api/files/1/delete", "{}"); code != 404 {
		t.Errorf("удалил из архива: %d", code)
	}

	// СДО отдаёт прошедший ещё раз: второй раз в архив он не идёт.
	t.b.store.Update(func(s *storage.State) {
		s.Deadlines["5"] = &storage.Deadline{ID: 5, Name: "прошёл", Time: now.Add(-day).Unix()}
		s.KeepPast(*s.Deadlines["5"])
		if f, p := oldStuff(s, now); len(f)+len(p) != 0 {
			t.Errorf("повтор: %v %v", f, p)
		}
	})

	if code, _ := t.c.do(10, "POST", "/api/semesters/1/return", "{}"); code != 403 {
		t.Errorf("староста вернул: %d", code)
	}
	if code, r := t.c.do(adminID, "POST", "/api/semesters/1/return", "{}"); code != 200 || len(r["list"].([]any)) != 0 {
		t.Errorf("не вернул: %d %v", code, r)
	}
	if code, _ := t.c.do(adminID, "POST", "/api/semesters/1/return", "{}"); code != 404 {
		t.Errorf("вернул дважды: %d", code)
	}
	t.b.store.View(func(s *storage.State) {
		if len(s.Files) != 2 || s.Files[0].ID != 1 || len(s.Past) != 3 {
			t.Errorf("вернулось: %+v %+v", s.Files, s.Past)
		}
	})
}

func TestSemesterTitle(t *testing.T) {
	for in, want := range map[string]string{
		"2026-09-01": "Осенний семестр 2026/27", "2026-12-24": "Осенний семестр 2026/27", "2027-01-20": "Осенний семестр 2026/27",
		"2027-02-08": "Весенний семестр 2026/27", "2027-08-30": "Весенний семестр 2026/27", "2099-10-01": "Осенний семестр 2099/00",
	} {
		d, _ := time.Parse("2006-01-02", in)
		if got := semesterTitle(d); got != want {
			t.Errorf("%s → %s", in, got)
		}
	}
}
