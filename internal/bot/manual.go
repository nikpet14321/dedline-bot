package bot

// Свои дедлайны: то, чего нет в СДО («реферат к пятнице», сказанный на паре).
// Добавлять, менять и удалять могут владелец бота и редакторы (EDITORS). Такие дедлайны
// попадают в закреп, /deadlines и напоминания так же, как задания из СДО.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

const (
	manualKind = "manual"
	noCourse   = "Своё" // вместо предмета, если его не указали
)

const addHelp = `✍️ <b>Свой дедлайн</b> (то, чего нет в СДО)

<code>/add 25.12 Физика: реферат по оптике</code> — до 23:59 25 декабря
<code>/add 25.12 18:00 Физика: реферат</code> — со временем
<code>/add завтра 10:00 Отчёт по практике</code>
<code>/add пт Матан: ДЗ 5</code>

Дата: ДД.ММ, ДД.ММ.ГГГГ, сегодня, завтра, послезавтра или день недели (пн…вс).
Время необязательно (по умолчанию 23:59). «Курс:» перед названием — тоже.

/manual — список своих дедлайнов (там же кнопки удаления)
/edit номер новая_дата [время] [название] — изменить
/del номер — удалить`

func (b *Bot) isEditorID(id int64) bool {
	if b.isAdminID(id) {
		return true
	}
	for _, e := range b.cfg.Editors {
		if e == id {
			return true
		}
	}
	return false
}

var weekdayByName = map[string]time.Weekday{
	"пн": time.Monday, "понедельник": time.Monday,
	"вт": time.Tuesday, "вторник": time.Tuesday,
	"ср": time.Wednesday, "среда": time.Wednesday, "среду": time.Wednesday,
	"чт": time.Thursday, "четверг": time.Thursday,
	"пт": time.Friday, "пятница": time.Friday, "пятницу": time.Friday,
	"сб": time.Saturday, "суббота": time.Saturday, "субботу": time.Saturday,
	"вс": time.Sunday, "воскресенье": time.Sunday,
}

var (
	dateRe  = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})(?:\.(\d{2}|\d{4}))?$`)
	clockRe = regexp.MustCompile(`^(\d{1,2})[:.](\d{2})$`)
)

// parseAdd разбирает «25.12 18:00 Физика: реферат». Возвращает срок, курс (может быть пустым) и название.
func parseAdd(args string, now time.Time, loc *time.Location) (time.Time, string, string, error) {
	when, rest, err := parseWhen(args, now, loc)
	if err != nil {
		return time.Time{}, "", "", err
	}
	if rest == "" {
		return time.Time{}, "", "", errors.New("не хватает названия")
	}
	course, name := splitCourse(rest)
	return when, course, name, nil
}

// splitCourse делит «Физика: реферат» на курс и название.
func splitCourse(s string) (course, name string) {
	if i := strings.Index(s, ":"); i > 0 && i <= 40 && strings.TrimSpace(s[i+1:]) != "" {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
	}
	return "", s
}

// parseWhen разбирает срок в начале строки и возвращает его вместе с остатком.
func parseWhen(args string, now time.Time, loc *time.Location) (time.Time, string, error) {
	now = now.In(loc)
	f := strings.Fields(args)
	if len(f) == 0 {
		return time.Time{}, "", errors.New("нужны дата и название")
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var day time.Time
	explicitYear, dateGiven, weekdayGiven := false, false, false
	w := strings.ToLower(f[0])
	wd, isWeekday := weekdayByName[w]
	switch {
	case w == "сегодня":
		day = today
	case w == "завтра":
		day = today.AddDate(0, 0, 1)
	case w == "послезавтра":
		day = today.AddDate(0, 0, 2)
	case isWeekday:
		weekdayGiven = true
		day = today.AddDate(0, 0, (int(wd)-int(today.Weekday())+7)%7)
	default:
		dateGiven = true
		m := dateRe.FindStringSubmatch(f[0])
		if m == nil {
			return time.Time{}, "", fmt.Errorf("не понял дату %q", f[0])
		}
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y := now.Year()
		if m[3] != "" {
			explicitYear = true
			y, _ = strconv.Atoi(m[3])
			if y < 100 {
				y += 2000
			}
		}
		if mo < 1 || mo > 12 || d < 1 || d > 31 {
			return time.Time{}, "", fmt.Errorf("нет такой даты: %s", f[0])
		}
		day = time.Date(y, time.Month(mo), d, 0, 0, 0, 0, loc)
		if day.Day() != d { // 31.02 и т.п.
			return time.Time{}, "", fmt.Errorf("нет такой даты: %s", f[0])
		}
	}
	f = f[1:]

	hh, mm := 23, 59
	if len(f) > 0 {
		if m := clockRe.FindStringSubmatch(f[0]); m != nil {
			hh, _ = strconv.Atoi(m[1])
			mm, _ = strconv.Atoi(m[2])
			if hh > 23 || mm > 59 {
				return time.Time{}, "", fmt.Errorf("нет такого времени: %s", f[0])
			}
			f = f[1:]
		}
	}
	when := time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, loc)
	if !when.After(now) {
		switch {
		case weekdayGiven:
			when = when.AddDate(0, 0, 7) // «пт», а сегодня пятница и время прошло — следующая пятница
		case dateGiven && !explicitYear && now.Sub(when) > 24*time.Hour:
			when = when.AddDate(1, 0, 0) // «10.01» в декабре — это январь следующего года
		default:
			return time.Time{}, "", errors.New("этот срок уже прошёл")
		}
	}
	return when, strings.Join(f, " "), nil
}

func userName(u *tgbotapi.User) string {
	if u == nil {
		return ""
	}
	n := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if n == "" && u.UserName != "" {
		n = "@" + u.UserName
	}
	return n
}

func (b *Bot) cmdAdd(ctx context.Context, m *tgbotapi.Message) {
	args := strings.TrimSpace(m.CommandArguments())
	if args == "" {
		b.reply(m, addHelp)
		return
	}
	if m.From == nil || !b.isEditorID(m.From.ID) {
		b.reply(m, "Добавлять дедлайны могут только владелец бота и редакторы (настройка EDITORS).")
		return
	}
	when, course, name, err := parseAdd(args, b.now(), b.cfg.Location)
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error())+"\n\n"+addHelp)
		return
	}
	d := b.saveManual(when, course, name, userName(m.From))
	line := deadlineLine(&d, b.cfg.Location, b.now())
	n := -d.ID
	b.replyKB(m, fmt.Sprintf("✅ Добавил дедлайн №%d:\n%s\n\nНапомню вместе с остальными.", n, line),
		keyboard(row(btn("🗑 Удалить", fmt.Sprintf("rm:%d", n)), btn("📋 Все дедлайны", "dl"))))
	if m.Chat.ID != b.cfg.GroupChatID { // в группе ответ на /add и так всем виден
		b.announceManual(ctx, &d)
	}
	b.updatePinned(ctx)
}

// saveManual записывает свой дедлайн в состояние и возвращает его копию.
func (b *Bot) saveManual(when time.Time, course, name, by string) storage.Deadline {
	if course == "" {
		course = noCourse
	}
	var d storage.Deadline
	b.store.Update(func(s *storage.State) {
		s.ManualSeq++
		d = storage.Deadline{ID: -int64(s.ManualSeq), Name: name, Kind: manualKind, Course: course,
			Time: when.Unix(), Sent: map[string]bool{}, AddedBy: by}
		markPassed(&d, b.now())
		c := d
		s.Deadlines[manualKey(s.ManualSeq)] = &c
	})
	return d
}

func (b *Bot) announceManual(ctx context.Context, d *storage.Deadline) {
	b.postGroup(ctx, fmt.Sprintf("✍️ <b>Новый дедлайн</b> (добавил(а) %s)\n\n%s", esc(d.AddedBy), deadlineLine(d, b.cfg.Location, b.now())),
		keyboard(row(btn("📋 Все дедлайны", "dl"))))
}

func manualKey(n int) string { return "m" + strconv.Itoa(n) }

func (b *Bot) manualList() []*storage.Deadline {
	var list []*storage.Deadline
	now := b.now().Unix()
	b.store.View(func(s *storage.State) {
		for _, d := range s.Deadlines {
			if d.Kind == manualKind && d.Time > now {
				c := *d
				list = append(list, &c)
			}
		}
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Time < list[j].Time })
	return list
}

func (b *Bot) manualScreen() screen {
	list := b.manualList()
	if len(list) == 0 {
		return screen{"✍️ Своих дедлайнов нет.\n\n" + addHelp, nil}
	}
	loc := b.cfg.Location
	var sb strings.Builder
	sb.WriteString("✍️ <b>Свои дедлайны</b>\n")
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, d := range list {
		fmt.Fprintf(&sb, "\n<b>№%d</b> %s", -d.ID, deadlineLine(d, loc, b.now()))
		if d.AddedBy != "" {
			fmt.Fprintf(&sb, "\n   добавил(а): %s", esc(d.AddedBy))
		}
		sb.WriteString("\n")
		if len(rows) < 8 {
			t := time.Unix(d.Time, 0).In(loc)
			rows = append(rows, row(btn(cut(fmt.Sprintf("🗑 №%d · %s · %s", -d.ID, t.Format("02.01"), d.Name), 40), fmt.Sprintf("rm:%d", -d.ID))))
		}
	}
	sb.WriteString("\nИзменить: /edit номер новая_дата [время] [название].\nУдалить: кнопкой ниже или /del номер.")
	return screen{sb.String(), keyboard(rows...)}
}

// editManual меняет свой дедлайн №n. Пустые курс и название остаются прежними.
// Если сдвинулся срок, напоминания отсчитываются заново.
func (b *Bot) editManual(ctx context.Context, n int, when time.Time, course, name string, by *tgbotapi.User, announce bool) (storage.Deadline, error) {
	if by == nil || !b.isEditorID(by.ID) {
		return storage.Deadline{}, errors.New("менять дедлайны могут только владелец бота и редакторы")
	}
	var old, cur storage.Deadline
	found := false
	b.store.Update(func(s *storage.State) {
		d, ok := s.Deadlines[manualKey(n)]
		if !ok || d.Kind != manualKind {
			return
		}
		found, old = true, *d
		if course != "" {
			d.Course = course
		}
		if name != "" {
			d.Name = name
		}
		if d.Time != when.Unix() {
			d.Time, d.Sent = when.Unix(), map[string]bool{}
			markPassed(d, b.now())
		}
		cur = *d
	})
	if !found {
		return cur, fmt.Errorf("своего дедлайна №%d нет (может, уже удалён)", n)
	}
	if old.Time == cur.Time && old.Name == cur.Name && old.Course == cur.Course {
		return cur, nil
	}
	if announce {
		loc := b.cfg.Location
		text := fmt.Sprintf("✏️ <b>Дедлайн изменён</b> (изменил(а) %s)\n\n%s", esc(userName(by)), deadlineLine(&cur, loc, b.now()))
		if old.Time != cur.Time {
			text += "\n   было: " + shortDate(time.Unix(old.Time, 0).In(loc))
		}
		if old.Name != cur.Name || old.Course != cur.Course {
			text += fmt.Sprintf("\n   раньше назывался: %s — %s", esc(old.Course), esc(old.Name))
		}
		b.postGroup(ctx, text, keyboard(row(btn("📋 Все дедлайны", "dl"))))
	}
	b.updatePinned(ctx)
	return cur, nil
}

const editHelp = `✏️ <b>Изменить свой дедлайн</b>

<code>/edit 3 26.12</code> — перенести №3 на 26 декабря, время прежнее
<code>/edit 3 26.12 18:00</code> — новые дата и время
<code>/edit 3 26.12 18:00 Физика: реферат</code> — ещё и название

Номера — в /manual.`

func (b *Bot) cmdEdit(ctx context.Context, m *tgbotapi.Message) {
	f := strings.Fields(m.CommandArguments())
	if len(f) < 2 {
		b.reply(m, editHelp)
		return
	}
	if m.From == nil || !b.isEditorID(m.From.ID) {
		b.reply(m, "Менять дедлайны могут только владелец бота и редакторы (настройка EDITORS).")
		return
	}
	n, err := strconv.Atoi(strings.TrimPrefix(f[0], "№"))
	if err != nil || n <= 0 {
		b.reply(m, "❌ Первым должен идти номер дедлайна.\n\n"+editHelp)
		return
	}
	f = f[1:]
	if len(f) == 1 || !clockRe.MatchString(f[1]) { // время не указали — оставляем прежнее
		clock := ""
		b.store.View(func(s *storage.State) {
			if d, ok := s.Deadlines[manualKey(n)]; ok {
				clock = time.Unix(d.Time, 0).In(b.cfg.Location).Format("15:04")
			}
		})
		if clock != "" {
			f = append([]string{f[0], clock}, f[1:]...)
		}
	}
	when, rest, err := parseWhen(strings.Join(f, " "), b.now(), b.cfg.Location)
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error())+"\n\n"+editHelp)
		return
	}
	course, name := splitCourse(rest)
	d, err := b.editManual(ctx, n, when, course, name, m.From, m.Chat.ID != b.cfg.GroupChatID)
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error()))
		return
	}
	b.reply(m, fmt.Sprintf("✏️ Дедлайн №%d теперь такой:\n%s", n, deadlineLine(&d, b.cfg.Location, b.now())))
}

// removeManual удаляет свой дедлайн №n. Возвращает строку о нём (для сообщения) или ошибку.
func (b *Bot) removeManual(ctx context.Context, n int, by *tgbotapi.User, announce bool) (string, error) {
	if by == nil || !b.isEditorID(by.ID) {
		return "", errors.New("удалять дедлайны могут только владелец бота и редакторы")
	}
	var d *storage.Deadline
	b.store.Update(func(s *storage.State) {
		if x, ok := s.Deadlines[manualKey(n)]; ok && x.Kind == manualKind {
			d = x
			delete(s.Deadlines, manualKey(n))
		}
	})
	if d == nil {
		return "", fmt.Errorf("своего дедлайна №%d нет (может, уже удалён)", n)
	}
	line := deadlineLine(d, b.cfg.Location, b.now())
	if announce {
		b.postGroup(ctx, fmt.Sprintf("❌ <b>Дедлайн отменён</b> (удалил(а) %s)\n\n%s", esc(userName(by)), line), nil)
	}
	b.updatePinned(ctx)
	return line, nil
}

func (b *Bot) cmdDel(ctx context.Context, m *tgbotapi.Message) {
	arg := strings.TrimPrefix(strings.TrimSpace(m.CommandArguments()), "№")
	n, err := strconv.Atoi(arg)
	if err != nil || n <= 0 {
		b.replyScreen(m, b.manualScreen())
		return
	}
	line, err := b.removeManual(ctx, n, m.From, m.Chat.ID != b.cfg.GroupChatID)
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error()))
		return
	}
	b.reply(m, "🗑 Удалил:\n"+line)
}
