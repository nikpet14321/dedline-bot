package bot

// Материалы к экзаменам: вопросы, билеты и конспекты. Это те же файлы, что и домашка, только с пометкой.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

// examKinds — виды материалов в том порядке, в котором их показываем.
var examKinds = []struct{ id, title string }{{"q", "Вопросы"}, {"t", "Билеты"}, {"n", "Конспекты"}}

func examKind(id string) string {
	for _, k := range examKinds {
		if k.id == id {
			return k.title
		}
	}
	return ""
}

var (
	aboutExam    = regexp.MustCompile(`(?i)экзам|зач[её]т`)
	aboutTickets = regexp.MustCompile(`(?i)(^|[^\p{L}])билет`)
	aboutNotes   = regexp.MustCompile(`(?i)конспект|шпаргалк`)
	aboutAsk     = regexp.MustCompile(`(?i)вопрос`)
)

// guessExam узнаёт материал к экзамену по подписи или названию файла. Не уверен — считает домашкой,
// поменять можно кнопкой.
func guessExam(s string) string {
	switch exam := aboutExam.MatchString(s); {
	case aboutTickets.MatchString(s):
		return "t"
	case exam && aboutNotes.MatchString(s):
		return "n"
	case exam && aboutAsk.MatchString(s):
		return "q"
	}
	return ""
}

func fileEmoji(f storage.HomeworkFile) string {
	switch {
	case f.Exam != "":
		return "🎓"
	case f.Type == typePhoto:
		return "🖼"
	case f.Type == typeSlides:
		return "📊"
	case f.Type == typeWord:
		return "📝"
	}
	return "📄"
}

func (b *Bot) examFiles() []storage.HomeworkFile {
	return slices.DeleteFunc(b.readyFiles(), func(f storage.HomeworkFile) bool { return f.Exam == "" })
}

// countMaterials — сколько материалов есть к экзамену по предмету.
func (b *Bot) countMaterials(title string) (n int) {
	for _, f := range b.examFiles() {
		if sameSubject(title, f.Subject) {
			n++
		}
	}
	return n
}

// materialCounts — предмет ближайшего экзамена → сколько к нему материалов.
func (b *Bot) materialCounts() map[string]int {
	out := map[string]int{}
	if len(b.examFiles()) == 0 {
		return out
	}
	lessons, _ := b.scheduleData()
	for _, o := range upcomingControls(lessons, b.now(), b.cfg.Location, examsHorizon) {
		_, title := splitType(o.Lesson)
		if _, done := out[title]; !done {
			out[title] = b.countMaterials(title)
		}
	}
	return out
}

func (b *Bot) setExam(set []storage.HomeworkFile, kind string) error {
	if kind != "" && examKind(kind) == "" {
		return fmt.Errorf("неизвестный вид материала %q", kind)
	}
	err := b.updateSet(set, func(f *storage.HomeworkFile) { f.Exam = kind })
	if err != nil {
		log.Printf("файлы: не удалось сохранить вид материала: %v", err)
	}
	return err
}

// ---------- экраны в личке ----------

// materialsButton ведёт в личку: в группе файлы не показываем.
func (b *Bot) materialsButton(show bool) []tgbotapi.InlineKeyboardButton {
	link := b.fileLink("exam")
	if !show || link == "" {
		return nil
	}
	return row(tgbotapi.NewInlineKeyboardButtonURL("📚 Материалы к экзаменам", link))
}

func examPickScreen(id int, set []storage.HomeworkFile) screen {
	rows := [][]tgbotapi.InlineKeyboardButton{row(btn("📚 Домашка", fmt.Sprintf("f:T:%d:", id)))}
	for _, k := range examKinds {
		rows = append(rows, row(btn("🎓 К экзамену: "+strings.ToLower(k.title), fmt.Sprintf("f:T:%d:%s", id, k.id))))
	}
	return screen{"🎓 <b>Что это?</b>\n\n" + fileLines(set) + "\nМатериалы к экзамену видны ещё и в карточке экзамена.",
		keyboard(append(rows, row(btn("◀️ Назад", fmt.Sprintf("f:k:%d", id))))...)}
}

var allFilesRow = row(btn("◀️ Все файлы", "f:l"))

func (b *Bot) materialsScreen() screen {
	count := map[string]int{}
	var subjects []string
	for _, f := range b.examFiles() {
		if count[f.Subject]++; count[f.Subject] == 1 {
			subjects = append(subjects, f.Subject)
		}
	}
	if len(subjects) == 0 {
		return screen{"🎓 <b>Материалы к экзаменам</b>\n\nПока ничего нет.", keyboard(allFilesRow)}
	}
	slices.Sort(subjects)
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, s := range subjects[:min(len(subjects), 60)] {
		rows = append(rows, row(btn(fmt.Sprintf("%s · %d", cut(s, 50), count[s]), "f:m:"+subjectHash(s))))
	}
	return screen{"🎓 <b>Материалы к экзаменам</b>\n\nВыбери предмет.", keyboard(append(rows, allFilesRow)...)}
}

func (b *Bot) subjectMaterials(hash string) screen {
	var rows [][]tgbotapi.InlineKeyboardButton
	subject, total := "", 0
	files := b.examFiles()
	for _, k := range examKinds {
		for _, f := range files {
			if f.Exam != k.id || subjectHash(f.Subject) != hash {
				continue
			}
			subject = f.Subject
			if total++; total <= filesInList {
				rows = append(rows, row(btn(cut(k.title+" · "+f.Title, 60), fmt.Sprintf("f:g:%d", f.ID))))
			}
		}
	}
	if total == 0 {
		return b.materialsScreen()
	}
	text := "🎓 <b>" + esc(subject) + "</b>\n\nНажми на файл, и я пришлю его сюда."
	if total > filesInList {
		text += fmt.Sprintf(" Здесь %d из %d, остальные — в списке всех файлов.", filesInList, total)
	}
	return screen{text, keyboard(append(rows, row(btn("◀️ Все предметы", "f:e")))...)}
}

// ---------- приложение ----------

func (b *Bot) apiFileExam(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	f, err := b.fileFor(r, u)
	if err != nil {
		return nil, err
	}
	if !b.isEditorID(u.ID) {
		return nil, apiErr{http.StatusForbidden, "Менять файлы могут только " + editorsOnly + "."}
	}
	var in struct {
		Exam string `json:"exam"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if in.Exam != "" && examKind(in.Exam) == "" {
		return nil, apiErr{http.StatusBadRequest, "Не понял, что это за материал."}
	}
	if err := b.setExam([]storage.HomeworkFile{f}, in.Exam); err != nil {
		return nil, err
	}
	f.Exam = in.Exam
	return newFileDTO(f, true), nil
}
