package bot

// Домашние задания и материалы к экзаменам: PDF, Word, презентации и фото. Владелец бота, староста или зам (EDITORS) присылает файл боту в личку
// и выбирает предмет, а все участники чата группы скачивают его через приложение или /files.
// Сам файл лежит на серверах Telegram, у бота хранится только ссылка на него (file_id).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const (
	maxFiles       = 2000      // защита от бесконечного роста state.json
	maxFileSize    = 15 << 20  // один файл
	maxFilesTotal  = 120 << 20 // все файлы группы вместе
	maxFileTitle   = 120
	maxFileSubject = 100
	filesInList    = 30             // сколько файлов предмета показывать кнопками в чате
	draftTTL       = 24 * time.Hour // брошенная загрузка тоже занимает место, поэтому долго не держим
	namingTTL      = time.Hour
	memberTTL      = 10 * time.Minute
)

const filesReadOnly = "Файлы добавляют " + editorsOnly + ". Скачать домашку можно в /files."

// filesHelp — подсказка для тех, кто добавляет файлы.
const filesHelp = "Чтобы добавить домашку, пришли мне сюда, в личку, файл до 15 МБ: PDF, Word, презентацию или фото. Предмет можно написать в подписи: <code>Физика</code> или <code>Физика: ДЗ 5</code>. Материалы к экзамену — так же: <code>Физика: билеты</code>."

const fileTypes = "PDF, Word, презентации и фото"

// ---------- кто может пользоваться ----------

type memberCache struct {
	mu    sync.Mutex
	until map[int64]time.Time // до какого времени верим, что человек в группе
}

// isMember проверяет через Telegram, состоит ли человек в чате группы. Отказ не запоминаем:
// человека могли только что добавить.
func (b *Bot) isMember(id int64) (bool, error) {
	if b.isEditorID(id) {
		return true, nil
	}
	if b.groupID() == 0 {
		return false, nil
	}
	now := b.now()
	b.members.mu.Lock()
	known := now.Before(b.members.until[id])
	b.members.mu.Unlock()
	if known {
		return true, nil
	}
	cm, err := b.api.GetChatMember(tgbotapi.GetChatMemberConfig{ChatConfigWithUser: tgbotapi.ChatConfigWithUser{ChatID: b.groupID(), UserID: id}})
	if err != nil {
		var te *tgbotapi.Error
		if errors.As(err, &te) && te.Code == http.StatusBadRequest {
			msg := strings.ToLower(te.Message)
			for _, s := range []string{"user not found", "member not found", "participant_id_invalid", "user_id_invalid"} {
				if strings.Contains(msg, s) {
					return false, nil
				}
			}
		}
		return false, err
	}
	ok := cm.IsCreator() || cm.IsAdministrator() || cm.Status == "member" || cm.Status == "restricted" && cm.IsMember
	if ok {
		b.rememberMember(id)
	}
	return ok, nil
}

// rememberMember — человек точно в группе: так сказал Telegram или он сам только что там написал.
func (b *Bot) rememberMember(id int64) {
	b.members.mu.Lock()
	defer b.members.mu.Unlock()
	if b.members.until == nil || len(b.members.until) > 1000 {
		b.members.until = map[int64]time.Time{}
	}
	b.members.until[id] = b.now().Add(memberTTL)
}

const (
	notMember     = "Это доступно только участникам чата группы."
	memberUnknown = "Не получилось проверить, что ты в чате группы. Попробуй чуть позже."
)

// memberProblem — что ответить тому, кто не в группе. Пусто — всё в порядке.
func (b *Bot) memberProblem(id int64) string {
	ok, err := b.isMember(id)
	switch {
	case err != nil:
		log.Printf("не удалось проверить участника группы: %v", err)
		return memberUnknown
	case !ok:
		return notMember
	}
	return ""
}

// ---------- предметы ----------

func plain(s string) string { return strings.ReplaceAll(strings.ToLower(clean(s)), "ё", "е") }

func subjectHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}

// fileSubjects — предметы из расписания и те, что уже вписали вручную.
func (b *Bot) fileSubjects() []string {
	seen := map[string]bool{}
	var list []string
	add := func(s string) {
		if s = clean(s); s != "" && !seen[plain(s)] {
			seen[plain(s)] = true
			list = append(list, s)
		}
	}
	b.store.View(func(s *storage.State) {
		for _, l := range s.Lessons {
			if !l.AllDay {
				_, title := splitType(l)
				add(title)
			}
		}
		if len(list) == 0 {
			for _, c := range s.Courses {
				add(c.Name)
			}
		}
		for _, f := range s.Files {
			add(f.Subject)
		}
	})
	sort.Strings(list)
	return list
}

// matchSubject ищет предмет по названию, сокращению («АиСД») или началу названия.
func matchSubject(list []string, s string) string {
	q := plain(s)
	if q == "" {
		return ""
	}
	var starts []string
	for _, x := range list {
		if plain(x) == q || plain(courseAbbr(x)) == q {
			return x
		}
		if strings.HasPrefix(plain(x), q) {
			starts = append(starts, x)
		}
	}
	if len(starts) == 1 && len([]rune(q)) >= 4 {
		return starts[0]
	}
	return ""
}

var subjectNoise = regexp.MustCompile(`\([^)]*\)|\d+|[^\p{L}\s]|(?i:семестр|часть)`)

// sameSubject — один ли это предмет. В СДО и в расписании названия немного отличаются:
// «Физика (часть 2)» и «Физика», «Алгоритмы и структуры данных» и «АиСД».
func sameSubject(a, b string) bool {
	x, y := plain(subjectNoise.ReplaceAllString(a, " ")), plain(subjectNoise.ReplaceAllString(b, " "))
	if x == "" || y == "" {
		return false
	}
	return x == y || plain(courseAbbr(a)) == y || plain(courseAbbr(b)) == x
}

// readCaption достаёт из подписи к файлу предмет и название. Что не понял — оставляет пустым.
func readCaption(list []string, caption string) (subject, title string) {
	caption = clean(caption)
	if s := matchSubject(list, caption); s != "" {
		return s, ""
	}
	if i := strings.Index(caption, ":"); i > 0 {
		if s := matchSubject(list, caption[:i]); s != "" {
			return s, clean(caption[i+1:])
		}
	}
	return "", caption
}

// ---------- хранение ----------

func sizeText(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d КБ", (n+1023)>>10)
	}
	return strings.TrimSuffix(strings.ReplaceAll(fmt.Sprintf("%.1f", float64(n)/(1<<20)), ".", ","), ",0") + " МБ"
}

// filesUsed — сколько занимают все файлы, вместе с теми, где предмет ещё не выбран.
func filesUsed(files []storage.HomeworkFile) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return n
}

// readyFiles — файлы, у которых уже выбран предмет, от новых к старым.
func (b *Bot) readyFiles() []storage.HomeworkFile {
	var list []storage.HomeworkFile
	b.store.View(func(s *storage.State) {
		for i := len(s.Files) - 1; i >= 0; i-- {
			if s.Files[i].Subject != "" {
				list = append(list, s.Files[i])
			}
		}
	})
	return list
}

func sameSet(a, b storage.HomeworkFile) bool {
	return a.ID == b.ID || a.Album != "" && a.Album == b.Album && a.UserID == b.UserID
}

// fileSet — файл №id и те, что прислали вместе с ним одним сообщением.
func (b *Bot) fileSet(id int) []storage.HomeworkFile {
	var set []storage.HomeworkFile
	b.store.View(func(s *storage.State) {
		i := slices.IndexFunc(s.Files, func(f storage.HomeworkFile) bool { return f.ID == id })
		if i < 0 {
			return
		}
		for _, f := range s.Files {
			if sameSet(f, s.Files[i]) {
				set = append(set, f)
			}
		}
	})
	return set
}

func (b *Bot) updateSet(set []storage.HomeworkFile, fn func(f *storage.HomeworkFile)) error {
	return b.store.Update(func(s *storage.State) {
		for i := range s.Files {
			if slices.ContainsFunc(set, func(f storage.HomeworkFile) bool { return f.ID == s.Files[i].ID }) {
				fn(&s.Files[i])
			}
		}
	})
}

func (b *Bot) dropFiles(set []storage.HomeworkFile) error {
	return b.store.Update(func(s *storage.State) {
		s.Files = slices.DeleteFunc(s.Files, func(x storage.HomeworkFile) bool {
			return slices.ContainsFunc(set, func(f storage.HomeworkFile) bool { return f.ID == x.ID })
		})
	})
}

// ---------- приём файла в личке ----------

type naming struct {
	file int
	at   time.Time
}

// handlePrivate разбирает то, что прислали в личку не командой. false — это не про файлы.
func (b *Bot) handlePrivate(ctx context.Context, m *tgbotapi.Message) bool {
	switch {
	case m.From == nil:
		return false
	case b.takeTicketText(ctx, m):
		return true
	case (m.Document != nil || len(m.Photo) > 0) && !b.isEditorID(m.From.ID):
		text := capitalize(filesReadOnly)
		if m.Document == nil {
			text = "Скриншот к вопросу о боте пришли после команды /support, к идее — после /idea."
		}
		b.reply(m, text)
		return true
	case m.Document != nil || len(m.Photo) > 0:
		b.takeFile(m)
		return true
	case m.Sticker != nil:
		b.reply(m, "Стикер к вопросу о боте пришли после команды /support или ответом на моё сообщение об этом вопросе.")
		return true
	case m.Text != "" && !m.IsCommand():
		return b.takeSubject(m) || b.takeFreeText(ctx, m, m.Text)
	}
	return false
}

const (
	typePDF    = "pdf" // в state.json пусто: раньше других типов не было
	typeWord   = "word"
	typeSlides = "slides"
	typePhoto  = "photo"
)

var typeByMIME = map[string]string{
	"application/pdf":    typePDF,
	"application/msword": typeWord,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   typeWord,
	"application/vnd.oasis.opendocument.text":                                   typeWord,
	"application/vnd.ms-powerpoint":                                             typeSlides,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": typeSlides,
	"application/vnd.oasis.opendocument.presentation":                           typeSlides,
	"image/jpeg": typePhoto, "image/png": typePhoto, "image/webp": typePhoto, "image/heic": typePhoto, "image/heif": typePhoto,
}

var typeByExt = map[string]string{
	".pdf": typePDF, ".doc": typeWord, ".docx": typeWord, ".odt": typeWord, ".ppt": typeSlides, ".pptx": typeSlides, ".odp": typeSlides,
	".jpg": typePhoto, ".jpeg": typePhoto, ".png": typePhoto, ".webp": typePhoto, ".heic": typePhoto, ".heif": typePhoto,
}

// docType — тип присланного файла. Пусто — такие не принимаем.
func docType(d *tgbotapi.Document) string {
	switch mime := strings.ToLower(d.MimeType); mime {
	case "", "application/octet-stream", "application/zip": // некоторые приложения не знают тип, а docx и pptx внутри — zip
		return typeByExt[strings.ToLower(filepath.Ext(d.FileName))]
	default:
		return typeByMIME[mime]
	}
}

// incoming достаёт из сообщения файл или фото. false — такой тип не принимаем.
func incoming(m *tgbotapi.Message) (f storage.HomeworkFile, name string, ok bool) {
	if d := m.Document; d != nil {
		t := docType(d)
		f = storage.HomeworkFile{FileID: d.FileID, UniqueID: d.FileUniqueID, Size: int64(d.FileSize), Type: t}
		if t == typePDF {
			f.Type = ""
		}
		return f, clean(strings.TrimSuffix(d.FileName, filepath.Ext(d.FileName))), t != ""
	}
	p := m.Photo[len(m.Photo)-1] // последнее — самое большое
	return storage.HomeworkFile{FileID: p.FileID, UniqueID: p.FileUniqueID, Size: int64(p.FileSize), Type: typePhoto, Photo: true}, "", true
}

func (b *Bot) takeFile(m *tgbotapi.Message) {
	f, name, ok := incoming(m)
	if !ok {
		b.reply(m, "Такой файл не подойдёт. Принимаю "+fileTypes+".")
		return
	}
	if f.Size > maxFileSize {
		b.reply(m, fmt.Sprintf("❌ Файл слишком большой: %s, а можно до %s. Сожми его или раздели на части.", sizeText(f.Size), sizeText(maxFileSize)))
		return
	}
	subject, title := readCaption(b.fileSubjects(), m.Caption)
	if title == "" {
		title = name
	}
	now := b.now()
	noName := title == ""
	if noName {
		if title = "Без названия"; f.Type == typePhoto {
			title = "Фото от " + now.Format("02.01")
		}
	}
	f.Title, f.Subject, f.Exam = cut(title, maxFileTitle), subject, guessExam(m.Caption+" "+name)
	f.UserID, f.Author, f.At, f.Album = m.From.ID, userName(m.From), now, m.MediaGroupID

	var twin *storage.HomeworkFile
	full, asked, used := false, false, int64(0)
	err := b.store.Update(func(s *storage.State) {
		// Незаконченные загрузки: брошенные давно и этот же файл, присланный повторно.
		s.Files = slices.DeleteFunc(s.Files, func(x storage.HomeworkFile) bool {
			return x.Subject == "" && (now.Sub(x.At) > draftTTL || x.UserID == f.UserID && x.UniqueID == f.UniqueID)
		})
		for _, x := range s.Files {
			if x.UniqueID == f.UniqueID && f.UniqueID != "" && x.Subject != "" {
				c := x
				twin = &c
				return
			}
		}
		used = filesUsed(s.Files)
		if full = len(s.Files) >= maxFiles || used+f.Size > maxFilesTotal; full {
			return
		}
		s.FileSeq++
		f.ID = s.FileSeq
		// Несколько файлов одним сообщением приходят по одному: предмет у них общий.
		n := 0
		for _, x := range s.Files {
			if sameSet(x, f) {
				if n++; n == 1 {
					title = x.Title
				}
				if f.Exam == "" {
					f.Exam = x.Exam
				}
				asked = asked || x.Subject == ""
				if f.Subject == "" {
					f.Subject = x.Subject
				}
			}
		}
		if noName && n > 0 { // подпись Telegram даёт только первому фото
			f.Title = fmt.Sprintf("%s (%d)", cut(title, maxFileTitle-6), n+1)
		}
		s.Files = append(s.Files, f)
		if f.Subject != "" {
			for i := range s.Files {
				if sameSet(s.Files[i], f) && s.Files[i].Subject == "" {
					s.Files[i].Subject = f.Subject
				}
			}
		}
	})
	switch {
	case err != nil:
		log.Printf("файлы: не удалось сохранить: %v", err)
		b.reply(m, "❌ Не получилось сохранить файл. Попробуй ещё раз.")
	case twin != nil:
		b.reply(m, fmt.Sprintf("Такой файл уже есть: <b>%s</b>, «%s». Прислал(а) %s.", esc(twin.Subject), esc(twin.Title), esc(twin.Author)))
	case full:
		b.reply(m, fmt.Sprintf("❌ Для файла (%s) не хватает места: у группы занято %s из %s. Удали старые файлы в приложении, на вкладке «Файлы».",
			sizeText(f.Size), sizeText(used), sizeText(maxFilesTotal)))
	case f.Subject != "":
		b.replyScreen(m, b.savedScreen(f.ID))
	case !asked: // про остальные файлы того же сообщения не переспрашиваем
		b.replyScreen(m, b.pickScreen(f.ID))
	}
}

// takeSubject — человек нажал «Другой предмет» и написал название.
func (b *Bot) takeSubject(m *tgbotapi.Message) bool {
	n, ok := b.naming[m.From.ID]
	if !ok || b.now().Sub(n.at) > namingTTL {
		return false
	}
	name := clean(m.Text)
	if len([]rune(name)) > maxFileSubject {
		b.reply(m, fmt.Sprintf("Слишком длинно: можно до %d символов. Напиши короче.", maxFileSubject))
		return true
	}
	delete(b.naming, m.From.ID)
	if s := matchSubject(b.fileSubjects(), name); s != "" {
		name = s // чтобы «физика» и «Физика» не стали двумя предметами
	}
	set := b.fileSet(n.file)
	if len(set) == 0 {
		b.reply(m, "Этого файла уже нет. Пришли его ещё раз.")
		return true
	}
	if err := b.updateSet(set, func(f *storage.HomeworkFile) { f.Subject = name }); err != nil {
		log.Printf("файлы: не удалось сохранить предмет: %v", err)
		b.reply(m, "❌ Не получилось сохранить. Попробуй ещё раз.")
		return true
	}
	b.replyScreen(m, b.savedScreen(n.file))
	return true
}

// ---------- экраны в личке ----------
//
// Данные кнопок: f:l — предметы, f:h:хеш — файлы предмета, f:e и f:m:хеш — то же, но только к экзаменам, f:g:№ — прислать файл;
// для тех, кто добавляет файлы: f:c:№ — выбрать предмет, f:s:№:хеш — поставить его, f:n:№ — вписать свой,
// f:t:№ — домашка или к экзамену, f:T:№:тип — поставить, f:k:№ — вернуться к файлу, f:a:№ — сообщить группе, f:x:№ — удалить? f:X:№ — удалить.

func fileLines(set []storage.HomeworkFile) string {
	var sb strings.Builder
	for _, f := range set {
		sb.WriteString(fileEmoji(f) + " " + esc(f.Title) + "\n")
	}
	return sb.String()
}

func (b *Bot) pickScreen(id int) screen {
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, s := range b.fileSubjects() {
		if len(rows) == 60 { // больше Telegram может не принять
			break
		}
		rows = append(rows, row(btn(cut(s, 60), fmt.Sprintf("f:s:%d:%s", id, subjectHash(s)))))
	}
	rows = append(rows, row(btn("✍️ Другой предмет", fmt.Sprintf("f:n:%d", id))))
	return screen{"📚 <b>По какому предмету?</b>\n\n" + fileLines(b.fileSet(id)), keyboard(rows...)}
}

func (b *Bot) savedScreen(id int) screen {
	set := b.fileSet(id)
	if len(set) == 0 {
		return screen{"Этого файла уже нет.", keyboard(row(btn("📚 Все файлы", "f:l")))}
	}
	key := func(a string) string { return fmt.Sprintf("f:%s:%d", a, id) }
	var tell []tgbotapi.InlineKeyboardButton
	if b.groupID() != 0 && slices.ContainsFunc(set, func(f storage.HomeworkFile) bool { return !f.Announced }) {
		tell = row(btn("📣 Сообщить группе", key("a")))
	}
	where := "по команде /files"
	if b.appEnabled() {
		where = "в приложении на вкладке «Файлы» или " + where
	}
	kind := "📚 Домашка"
	if set[0].Exam != "" {
		kind = "🎓 К экзамену: " + strings.ToLower(examKind(set[0].Exam))
	}
	return screen{fmt.Sprintf("✅ <b>Сохранено: %s</b>\n"+kind+"\n\n%s\nСкачать могут все участники группы: %s.", esc(set[0].Subject), fileLines(set), where),
		keyboard(tell, row(btn("🎓 Домашка или к экзамену", key("t"))), row(btn("✏️ Сменить предмет", key("c")), btn("🗑 Удалить", key("x"))))}
}

func (b *Bot) filesScreen(who int64) screen {
	files := b.readyFiles()
	help := ""
	if b.isEditorID(who) {
		help = filesHelp
	}
	if len(files) == 0 {
		return screen{strings.TrimSpace("📚 <b>Домашка и материалы</b>\n\nПока ни одного файла. " + help), nil}
	}
	count := map[string]int{}
	var subjects []string
	for _, f := range files {
		if count[f.Subject]++; count[f.Subject] == 1 {
			subjects = append(subjects, f.Subject)
		}
	}
	sort.Strings(subjects)
	var rows [][]tgbotapi.InlineKeyboardButton
	if n := len(b.examFiles()); n > 0 {
		rows = append(rows, row(btn(fmt.Sprintf("🎓 К экзаменам · %d", n), "f:e")))
	}
	for _, s := range subjects {
		if len(rows) == 60 {
			break
		}
		rows = append(rows, row(btn(fmt.Sprintf("%s · %d", cut(s, 50), count[s]), "f:h:"+subjectHash(s))))
	}
	var used int64
	b.store.View(func(s *storage.State) { used = filesUsed(s.Files) })
	text := "📚 <b>Домашка и материалы</b>\n\nВыбери предмет, и я пришлю файл сюда."
	if help != "" {
		text += fmt.Sprintf("\n\n%s\n\nЗанято %s из %s.", help, sizeText(used), sizeText(maxFilesTotal))
	}
	return screen{text, keyboard(rows...)}
}

func (b *Bot) subjectScreen(hash string, who int64) screen {
	var rows [][]tgbotapi.InlineKeyboardButton
	subject, total := "", 0
	for _, f := range b.readyFiles() {
		if subjectHash(f.Subject) != hash {
			continue
		}
		subject = f.Subject
		if total++; total <= filesInList {
			rows = append(rows, row(btn(cut(fileEmoji(f)+" "+f.At.In(b.cfg.Location).Format("02.01")+" · "+f.Title, 60), fmt.Sprintf("f:g:%d", f.ID))))
		}
	}
	if total == 0 {
		return b.filesScreen(who)
	}
	text := "📚 <b>" + esc(subject) + "</b>\n\nНажми на файл, и я пришлю его сюда."
	if total > filesInList {
		text += fmt.Sprintf(" Здесь последние %d из %d.", filesInList, total)
	}
	return screen{text, keyboard(append(rows, row(btn("◀️ Все предметы", "f:l")))...)}
}

// fileLink открывает личку с ботом, и он сразу присылает файл.
func (b *Bot) fileLink(arg string) string {
	name := b.botName()
	if name == "" {
		return ""
	}
	return "https://t.me/" + name + "?start=" + arg
}

func (b *Bot) botName() string {
	if b.api == nil {
		return ""
	}
	return b.api.Self.UserName
}

func (b *Bot) cmdFiles(m *tgbotapi.Message) {
	if !m.Chat.IsPrivate() {
		var kb *tgbotapi.InlineKeyboardMarkup
		if link := b.fileLink("files"); link != "" {
			kb = keyboard(row(tgbotapi.NewInlineKeyboardButtonURL("📚 Открыть файлы", link)))
		}
		b.replyKB(m, "📚 Домашка и материалы к экзаменам — у меня в личке.", kb)
		return
	}
	if m.From == nil {
		return
	}
	if problem := b.memberProblem(m.From.ID); problem != "" {
		b.reply(m, problem)
		return
	}
	b.replyScreen(m, b.filesScreen(m.From.ID))
}

// startFiles обрабатывает ссылки ?start=files и ?start=f12. false — это обычный /start.
func (b *Bot) startFiles(m *tgbotapi.Message) bool {
	arg := strings.TrimSpace(m.CommandArguments())
	if !m.Chat.IsPrivate() || m.From == nil {
		return false
	}
	if arg == "files" {
		b.cmdFiles(m)
		return true
	}
	if arg == "exam" {
		if problem := b.memberProblem(m.From.ID); problem != "" {
			b.reply(m, problem)
		} else {
			b.replyScreen(m, b.materialsScreen())
		}
		return true
	}
	num, found := strings.CutPrefix(arg, "f")
	id, err := strconv.Atoi(num)
	if !found || err != nil {
		return false
	}
	if problem := b.memberProblem(m.From.ID); problem != "" {
		b.reply(m, problem)
		return true
	}
	sent := false
	set := b.fileSet(id)
	if len(set) == 0 { // ссылка из старого сообщения в группе: файл мог уйти в архив
		set = b.archivedSet(id)
	}
	for _, f := range set {
		if f.Subject == "" {
			continue
		}
		sent = true
		if problem := b.sendFile(m.Chat.ID, f); problem != "" {
			b.reply(m, "❌ "+problem)
			return true
		}
	}
	if !sent {
		b.reply(m, "Этот файл уже удалили. Остальные — в /files.")
	}
	return true
}

const tooManyFiles = "Слишком много файлов подряд. Подожди немного и попробуй ещё раз."

// sendFile присылает файл в личку. Возвращает, что ответить, если не вышло.
func (b *Bot) sendFile(chatID int64, f storage.HomeworkFile) (problem string) {
	if !b.filePace.allow(chatID, fileRate, time.Now()) {
		return tooManyFiles
	}
	caption := fmt.Sprintf("<b>%s</b>\n%s\n\nПрислал(а) %s, %s", esc(f.Subject), esc(f.Title), esc(f.Author), f.At.In(b.cfg.Location).Format("02.01.2006"))
	var msg tgbotapi.Chattable
	if f.Photo {
		p := tgbotapi.NewPhoto(chatID, tgbotapi.FileID(f.FileID))
		p.ParseMode, p.Caption = tgbotapi.ModeHTML, caption
		msg = p
	} else {
		d := tgbotapi.NewDocument(chatID, tgbotapi.FileID(f.FileID))
		d.ParseMode, d.Caption = tgbotapi.ModeHTML, caption
		msg = d
	}
	_, err := b.api.Send(msg)
	if err == nil {
		return ""
	}
	log.Printf("файлы: не удалось отправить №%d: %v", f.ID, err)
	var te *tgbotapi.Error
	if errors.As(err, &te) {
		switch {
		case te.Code == http.StatusForbidden:
			return "Я не могу написать тебе первым. Открой личку с ботом, нажми «Старт» и попробуй ещё раз."
		case te.Code == http.StatusTooManyRequests:
			return tooManyFiles
		case te.Code == http.StatusBadRequest:
			return "Telegram не отдаёт этот файл. Попроси того, кто его добавил, прислать ещё раз."
		}
	}
	return "Не получилось отправить файл. Попробуй ещё раз."
}

// announceFiles сообщает группе о новых файлах. Второй раз о том же не пишет.
func (b *Bot) announceFiles(ctx context.Context, id int) (answer string) {
	set := b.fileSet(id)
	var fresh []storage.HomeworkFile
	b.updateSet(set, func(f *storage.HomeworkFile) {
		if !f.Announced && f.Subject != "" {
			f.Announced = true
			fresh = append(fresh, *f)
		}
	})
	if len(fresh) == 0 {
		return "Группа об этом уже знает"
	}
	var kb *tgbotapi.InlineKeyboardMarkup
	if link := b.fileLink(fmt.Sprintf("f%d", id)); link != "" {
		kb = keyboard(row(tgbotapi.NewInlineKeyboardButtonURL("📥 Скачать", link)))
	}
	what := "📚 <b>Домашка"
	if fresh[0].Exam != "" {
		what = "🎓 <b>К экзамену"
	}
	b.postGroup(ctx, fmt.Sprintf(what+": %s</b>\n\n%s\nПрислал(а) %s", esc(fresh[0].Subject), fileLines(fresh), esc(fresh[0].Author)), kb)
	if b.quietNow() {
		return "Сейчас тихие часы. Напишу группе утром"
	}
	return "📣 Написал в группу"
}

// fileCallback — нажатия на кнопки f:…. Пустой экран — сообщение не меняем.
func (b *Bot) fileCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) (sc screen, answer string) {
	if problem := b.memberProblem(cq.From.ID); problem != "" {
		return screen{}, problem
	}
	p := strings.Split(cq.Data, ":")
	action, arg, hash := p[1], "", ""
	if len(p) > 2 {
		arg = p[2]
	}
	if len(p) > 3 {
		hash = p[3]
	}
	switch action {
	case "l":
		return b.filesScreen(cq.From.ID), ""
	case "h":
		return b.subjectScreen(arg, cq.From.ID), ""
	case "e":
		return b.materialsScreen(), ""
	case "m":
		return b.subjectMaterials(arg), ""
	}

	id, _ := strconv.Atoi(arg)
	set := b.fileSet(id)
	if len(set) == 0 {
		return screen{}, "Этого файла уже нет"
	}
	if action == "g" {
		for _, f := range set {
			if f.ID == id && f.Subject != "" {
				if problem := b.sendFile(cq.Message.Chat.ID, f); problem != "" {
					return screen{}, problem
				}
				return screen{}, "📄 Отправил"
			}
		}
		return screen{}, "Этого файла уже нет"
	}
	if !b.isEditorID(cq.From.ID) {
		return screen{}, "Это могут только " + editorsOnly
	}
	switch action {
	case "c":
		return b.pickScreen(id), ""
	case "k":
		return b.savedScreen(id), ""
	case "t":
		return examPickScreen(id, set), ""
	case "T":
		if err := b.setExam(set, hash); err != nil {
			return screen{}, "Не получилось сохранить, попробуй ещё раз"
		}
		return b.savedScreen(id), "✅ Сохранено"
	case "s":
		for _, s := range b.fileSubjects() {
			if subjectHash(s) != hash {
				continue
			}
			delete(b.naming, cq.From.ID)
			if err := b.updateSet(set, func(f *storage.HomeworkFile) { f.Subject = s }); err != nil {
				log.Printf("файлы: не удалось сохранить предмет: %v", err)
				return screen{}, "Не получилось сохранить, попробуй ещё раз"
			}
			return b.savedScreen(id), "✅ Сохранено"
		}
		return b.pickScreen(id), "Такого предмета больше нет, выбери другой"
	case "n":
		if b.naming == nil {
			b.naming = map[int64]naming{}
		}
		delete(b.asking, cq.From.ID)
		b.naming[cq.From.ID] = naming{id, b.now()}
		return screen{"✍️ <b>Напиши название предмета</b> одним сообщением.\n\n" + fileLines(set), keyboard(row(btn("◀️ К списку предметов", fmt.Sprintf("f:c:%d", id))))}, ""
	case "a":
		answer = b.announceFiles(ctx, id)
		return b.savedScreen(id), answer
	case "x":
		return screen{"🗑 <b>Удалить?</b>\n\n" + fileLines(set) + "\nОстальные больше не смогут скачать.", keyboard(
			row(btn("🗑 Удалить", fmt.Sprintf("f:X:%d", id)), btn("Оставить", fmt.Sprintf("f:k:%d", id))))}, ""
	case "X":
		if err := b.dropFiles(set); err != nil {
			log.Printf("файлы: не удалось удалить: %v", err)
			return screen{}, "Не получилось удалить, попробуй ещё раз"
		}
		return screen{"🗑 <b>Удалено</b>\n\n" + fileLines(set), keyboard(row(btn("📚 Все файлы", "f:l")))}, "🗑 Удалено"
	}
	return screen{}, ""
}

// ---------- приложение ----------

type fileDTO struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	At      int64  `json:"at"`
	Size    int64  `json:"size,omitempty"`
	Type    string `json:"type,omitempty"` // word, slides, photo; пусто — PDF
	Exam    string `json:"exam,omitempty"` // q, t, n; пусто — домашка
	CanDrop bool   `json:"canDrop,omitempty"`
}

func newFileDTO(f storage.HomeworkFile, canDrop bool) fileDTO {
	return fileDTO{ID: f.ID, Title: f.Title, Subject: f.Subject, Author: f.Author, At: f.At.Unix(), Size: f.Size, Type: f.Type, Exam: f.Exam, CanDrop: canDrop}
}

// apiFiles отдаёт все файлы, а с ?course=… — только по предмету дедлайна.
func (b *Bot) apiFiles(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	course := r.URL.Query().Get("course")
	list := []fileDTO{}
	switch b.memberProblem(u.ID) {
	case memberUnknown:
		return nil, apiErr{http.StatusBadGateway, memberUnknown}
	case notMember:
		return map[string]any{"member": false, "files": list}, nil
	}
	for _, f := range b.readyFiles() {
		if course != "" && !sameSubject(course, f.Subject) {
			continue
		}
		list = append(list, newFileDTO(f, b.isEditorID(u.ID)))
	}
	var used int64
	archive := 0
	b.store.View(func(s *storage.State) { used, archive = filesUsed(s.Files), len(s.Semesters) })
	return map[string]any{"member": true, "files": list, "used": used, "limit": maxFilesTotal, "maxSize": maxFileSize,
		"exams": b.materialCounts(), "archive": archive}, nil
}

// fileFor находит файл из адреса запроса и проверяет, что человек в группе. more — где ещё искать.
func (b *Bot) fileFor(r *http.Request, u webapp.User, more ...storage.HomeworkFile) (storage.HomeworkFile, error) {
	switch b.memberProblem(u.ID) {
	case memberUnknown:
		return storage.HomeworkFile{}, apiErr{http.StatusBadGateway, memberUnknown}
	case notMember:
		return storage.HomeworkFile{}, apiErr{http.StatusForbidden, notMember}
	}
	id, _ := strconv.Atoi(r.PathValue("id"))
	for _, f := range append(b.readyFiles(), more...) {
		if f.ID == id {
			return f, nil
		}
	}
	return storage.HomeworkFile{}, apiErr{http.StatusNotFound, "Этого файла уже нет."}
}

func (b *Bot) apiSendFile(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	f, err := b.fileFor(r, u, b.archivedFiles()...)
	if err != nil {
		return nil, err
	}
	if problem := b.sendFile(u.ID, f); problem != "" { // в личке номер чата совпадает с ID человека
		return nil, apiErr{http.StatusBadGateway, problem}
	}
	return map[string]bool{"ok": true}, nil
}

func (b *Bot) apiDeleteFile(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	f, err := b.fileFor(r, u)
	if err != nil {
		return nil, err
	}
	if !b.isEditorID(u.ID) {
		return nil, apiErr{http.StatusForbidden, "Удалять файлы могут только " + editorsOnly + "."}
	}
	if err := b.dropFiles([]storage.HomeworkFile{f}); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}
