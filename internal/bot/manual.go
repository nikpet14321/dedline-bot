package bot

// Свои дедлайны: то, чего нет в СДО («реферат к пятнице», сказанный на паре).
//
// Личные добавляет себе любой участник чата группы: их видит только он, напоминания приходят
// ему в личку. Общие добавляют владелец бота, староста и зам (EDITORS): они попадают в закреп,
// /deadlines и напоминания в чате так же, как задания из СДО.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

const (
	manualKind   = "manual"   // общий: лежит в State.Deadlines
	personalKind = "personal" // личный: лежит в State.Personal
	noCourse     = "Своё"     // вместо предмета, если его не указали
	maxPersonal  = 100        // личных дедлайнов у одного человека
)

const addHelp = `✍️ <b>Свой дедлайн</b> (то, чего нет в СДО)

Напиши мне в личку, и я напомню только тебе. Другие его не увидят.

<code>/add 25.12 Физика: реферат по оптике</code> — до 23:59 25 декабря
<code>/add 25.12 18:00 Физика: реферат</code> — со временем
<code>/add завтра 10:00 Отчёт по практике</code>
<code>/add пт Матан: ДЗ 5</code>

Дата: ДД.ММ, ДД.ММ.ГГГГ, сегодня, завтра, послезавтра или день недели (пн…вс).
Время необязательно (по умолчанию 23:59). «Курс:» перед названием — тоже.

/manual — список своих дедлайнов (там же кнопки удаления)
/edit номер новая_дата [время] [название] — изменить
/del номер — удалить`

// sharedNote — будет ли бот напоминать группе об общем дедлайне.
func sharedNote(d *storage.Deadline) string {
	if noRemind(d) {
		return "Его сдают лично, поэтому о сроке напоминать не буду."
	}
	return "Напомню всей группе вместе с остальными."
}

const editorsOnly = "владелец бота, староста и зам"

var (
	errSharedEdit = errors.New("общие дедлайны меняют только " + editorsOnly)
	errTooMany    = fmt.Errorf("у тебя уже %d личных дедлайнов, удали ненужные", maxPersonal)
)

func errNoManual(n int) error {
	return fmt.Errorf("своего дедлайна №%d нет (может, уже удалён)", n)
}

func (b *Bot) isEditorID(id int64) bool {
	if b.isAdminID(id) {
		return true
	}
	return slices.ContainsFunc(b.editors(), func(e storage.Editor) bool { return e.ID == id })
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

// viewer — чьи личные дедлайны можно показать в этом чате. 0 — ничьи: в группе их увидели бы все.
func viewer(chat *tgbotapi.Chat, u *tgbotapi.User) int64 {
	if chat == nil || u == nil || !chat.IsPrivate() {
		return 0
	}
	return u.ID
}

func (b *Bot) cmdAdd(ctx context.Context, m *tgbotapi.Message) {
	args := strings.TrimSpace(m.CommandArguments())
	if args == "" {
		b.reply(m, addHelp)
		return
	}
	if m.From == nil {
		return
	}
	shared := !m.Chat.IsPrivate()
	if shared && !b.isEditorID(m.From.ID) {
		b.reply(m, "Свой дедлайн добавь мне в личке: его увидишь только ты. Общие для группы добавляют "+editorsOnly+".")
		return
	}
	if problem := b.memberProblem(m.From.ID); problem != "" {
		b.reply(m, problem)
		return
	}
	when, course, name, err := parseAdd(args, b.now(), b.cfg.Location)
	if err != nil && !shared && b.aiOn() && whenRe.MatchString(args) {
		b.takeFreeText(ctx, m, args)
		return
	}
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error())+"\n\n"+addHelp)
		return
	}
	d, err := b.saveManual(when, course, name, m.From, shared)
	if err != nil {
		b.reply(m, "❌ "+esc(capitalize(err.Error()))+".")
		return
	}
	b.replyScreen(m, b.addedScreen(&d, m.From.ID))
	if shared {
		if !b.seenByGroup(m) { // в группе ответ на /add и так всем виден
			b.announceManual(ctx, &d)
		}
		b.updatePinned(ctx)
	}
}

// addedScreen — ответ тому, кто добавил свой дедлайн.
func (b *Bot) addedScreen(d *storage.Deadline, who int64) screen {
	line, n := deadlineLine(d, b.cfg.Location, b.now()), -d.ID
	text := fmt.Sprintf("✅ Добавил дедлайн №%d:\n%s\n\n%s", n, line, sharedNote(d))
	var share []tgbotapi.InlineKeyboardButton
	if d.Kind == personalKind {
		text = fmt.Sprintf("✅ Добавил личный дедлайн №%d:\n%s\n\nЕго видишь только ты. Напомню здесь, в личке.", n, line)
		if b.isEditorID(who) {
			share = row(btn("👥 Сделать общим для группы", fmt.Sprintf("sh:%d", n)))
		}
	}
	return screen{text, keyboard(share, row(btn("🗑 Удалить", fmt.Sprintf("rm:%d", n)), btn("📋 Все дедлайны", "dl")))}
}

// saveManual записывает свой дедлайн в состояние и возвращает его копию. Права проверяет тот, кто вызвал.
func (b *Bot) saveManual(when time.Time, course, name string, by *tgbotapi.User, shared bool) (storage.Deadline, error) {
	if course == "" {
		course = noCourse
	}
	var d storage.Deadline
	full := false
	err := b.store.Update(func(s *storage.State) {
		d = storage.Deadline{Name: name, Course: course, Time: when.Unix(), Sent: map[string]bool{}}
		to := s.Deadlines
		if shared {
			d.Kind, d.AddedBy = manualKind, userName(by)
		} else {
			d.Kind, d.OwnerID, to = personalKind, by.ID, s.Personal
			count := 0
			for _, x := range s.Personal {
				if x.OwnerID == by.ID {
					count++
				}
			}
			if full = count >= maxPersonal; full {
				return
			}
		}
		s.ManualSeq++
		d.ID = -int64(s.ManualSeq)
		markPassed(&d, b.now())
		setPlaces(s, &d)
		c := d
		to[manualKey(s.ManualSeq)] = &c
	})
	if full {
		return d, errTooMany
	}
	return d, err
}

func (b *Bot) announceManual(ctx context.Context, d *storage.Deadline) {
	if b.muted(muteManual) {
		return
	}
	b.postGroup(ctx, fmt.Sprintf("✍️ <b>Новый дедлайн</b> (добавил(а) %s)\n\n%s", esc(d.AddedBy), deadlineLine(d, b.cfg.Location, b.now())),
		keyboard(row(btn("📋 Все дедлайны", "dl"))))
}

func manualKey(n int) string { return "m" + strconv.Itoa(n) }

// findManual ищет дедлайн №n: личный — только у его хозяина, иначе общий. Вызывать под блокировкой состояния.
func findManual(s *storage.State, n int, who int64) *storage.Deadline {
	if d := s.Personal[manualKey(n)]; d != nil && who != 0 && d.OwnerID == who {
		return d
	}
	if d := s.Deadlines[manualKey(n)]; d != nil && d.Kind == manualKind {
		return d
	}
	return nil
}

func (b *Bot) canEditManual(d *storage.Deadline, id int64) bool {
	if d.Kind == personalKind {
		return d.OwnerID == id
	}
	return d.Kind == manualKind && b.isEditorID(id)
}

// personalDeadlines — будущие личные дедлайны одного человека.
func (b *Bot) personalDeadlines(who int64) []*storage.Deadline {
	if who == 0 {
		return nil
	}
	var list []*storage.Deadline
	now := b.now().Unix()
	b.store.View(func(s *storage.State) {
		for _, d := range s.Personal {
			if d.OwnerID == who && d.Time > now {
				c := *d
				list = append(list, &c)
			}
		}
	})
	sortDeadlines(list)
	return list
}

// manualList — личные дедлайны человека и общие, добавленные не из СДО.
func (b *Bot) manualList(who int64) []*storage.Deadline {
	list := b.personalDeadlines(who)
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

// seesNames — можно ли показать в ответе, кто добавил дедлайн: имена видят только участники группы.
func (b *Bot) seesNames(m *tgbotapi.Message) bool {
	return m.Chat.ID == b.groupID() || m.Chat.IsPrivate() && m.From != nil && b.memberProblem(m.From.ID) == ""
}

// manualScreen — свои дедлайны. who — чьи личные показать, names — писать ли, кто добавил общие.
func (b *Bot) manualScreen(who int64, names bool) screen {
	list := b.manualList(who)
	if len(list) == 0 {
		return screen{"✍️ Своих дедлайнов нет.\n\n" + addHelp, nil}
	}
	loc, closed := b.cfg.Location, b.closedOf(who)
	var sb strings.Builder
	sb.WriteString("✍️ <b>Свои дедлайны</b>\n")
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, d := range list {
		fmt.Fprintf(&sb, "\n<b>№%d</b> %s", -d.ID, deadlineLine(d, loc, b.now()))
		if isClosed(closed, d) {
			sb.WriteString("\n   ☑️ закрыт у тебя")
		}
		if d.AddedBy != "" && names {
			fmt.Fprintf(&sb, "\n   добавил(а): %s", esc(d.AddedBy))
		}
		sb.WriteString("\n")
		// В группе не знаем, кто нажмёт, поэтому кнопки есть у всех, а права проверяются при нажатии.
		if len(rows) < 8 && (who == 0 || b.canEditManual(d, who)) {
			t := time.Unix(d.Time, 0).In(loc)
			rows = append(rows, row(btn(cut(fmt.Sprintf("🗑 №%d · %s · %s", -d.ID, t.Format("02.01"), d.Name), 40), fmt.Sprintf("rm:%d", -d.ID))))
		}
	}
	if who != 0 {
		sb.WriteString("\n🔒 — личные, их видишь только ты. ✍️ — общие для группы.")
	}
	sb.WriteString("\nИзменить: /edit номер новая_дата [время] [название].\nУдалить: кнопкой ниже или /del номер.")
	return screen{sb.String(), keyboard(rows...)}
}

// editManual меняет дедлайн №n. Пустые курс и название остаются прежними.
// Если сдвинулся срок, напоминания отсчитываются заново. who — чьи личные дедлайны доступны (см. viewer),
// announce — написать группе, если дедлайн общий.
func (b *Bot) editManual(ctx context.Context, n int, when time.Time, course, name string, by *tgbotapi.User, who int64, announce bool) (storage.Deadline, error) {
	var old, cur storage.Deadline
	found, allowed := false, false
	b.store.Update(func(s *storage.State) {
		d := findManual(s, n, who)
		if d == nil {
			return
		}
		found, old = true, *d
		if allowed = by != nil && b.canEditManual(d, by.ID); !allowed {
			return
		}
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
		setPlaces(s, d)
		cur = *d
	})
	if !found {
		return cur, errNoManual(n)
	}
	if !allowed {
		return cur, errSharedEdit
	}
	if cur.Kind == personalKind || old.Time == cur.Time && old.Name == cur.Name && old.Course == cur.Course {
		return cur, nil
	}
	if announce && !b.muted(muteManual) {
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

// shareManual делает личный дедлайн общим для группы.
func (b *Bot) shareManual(ctx context.Context, n int, by *tgbotapi.User, who int64) (storage.Deadline, error) {
	if by == nil || !b.isEditorID(by.ID) {
		return storage.Deadline{}, errors.New("общие дедлайны добавляют только " + editorsOnly)
	}
	var out storage.Deadline
	found := false
	b.store.Update(func(s *storage.State) {
		d := findManual(s, n, who)
		if d == nil || d.Kind != personalKind || d.Time <= b.now().Unix() {
			return
		}
		found = true
		delete(s.Personal, manualKey(n))
		d.Kind, d.OwnerID, d.AddedBy, d.Sent = manualKind, 0, userName(by), map[string]bool{}
		markPassed(d, b.now())
		s.Deadlines[manualKey(n)] = d
		setPlaces(s, d)
		out = *d
	})
	if !found {
		return out, fmt.Errorf("личного дедлайна №%d нет (может, он уже общий или прошёл)", n)
	}
	b.announceManual(ctx, &out)
	b.updatePinned(ctx)
	return out, nil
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
	n, err := strconv.Atoi(strings.TrimPrefix(f[0], "№"))
	if err != nil || n <= 0 {
		b.reply(m, "❌ Первым должен идти номер дедлайна.\n\n"+editHelp)
		return
	}
	who := viewer(m.Chat, m.From)
	f = f[1:]
	if len(f) == 1 || !clockRe.MatchString(f[1]) { // время не указали — оставляем прежнее
		clock := ""
		b.store.View(func(s *storage.State) {
			if d := findManual(s, n, who); d != nil {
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
	d, err := b.editManual(ctx, n, when, course, name, m.From, who, !b.seenByGroup(m))
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error()))
		return
	}
	b.reply(m, fmt.Sprintf("✏️ Дедлайн №%d теперь такой:\n%s", n, deadlineLine(&d, b.cfg.Location, b.now())))
}

// removeManual удаляет дедлайн №n. Возвращает строку о нём (для сообщения) или ошибку. who и announce — как в editManual.
func (b *Bot) removeManual(ctx context.Context, n int, by *tgbotapi.User, who int64, announce bool) (string, error) {
	var d *storage.Deadline
	allowed := false
	b.store.Update(func(s *storage.State) {
		if d = findManual(s, n, who); d == nil {
			return
		}
		if allowed = by != nil && b.canEditManual(d, by.ID); !allowed {
			return
		}
		if d.Kind == personalKind {
			delete(s.Personal, manualKey(n))
		} else {
			delete(s.Deadlines, manualKey(n))
		}
	})
	if d == nil {
		return "", errNoManual(n)
	}
	if !allowed {
		return "", errSharedEdit
	}
	line := deadlineLine(d, b.cfg.Location, b.now())
	if d.Kind == personalKind {
		return line, nil
	}
	if announce && !b.muted(muteManual) {
		b.postGroup(ctx, fmt.Sprintf("❌ <b>Дедлайн отменён</b> (удалил(а) %s)\n\n%s", esc(userName(by)), line), nil)
	}
	b.updatePinned(ctx)
	return line, nil
}

func (b *Bot) cmdDel(ctx context.Context, m *tgbotapi.Message) {
	who := viewer(m.Chat, m.From)
	arg := strings.TrimPrefix(strings.TrimSpace(m.CommandArguments()), "№")
	n, err := strconv.Atoi(arg)
	if err != nil || n <= 0 {
		b.replyScreen(m, b.manualScreen(who, b.seesNames(m)))
		return
	}
	line, err := b.removeManual(ctx, n, m.From, who, !b.seenByGroup(m))
	if err != nil {
		b.reply(m, "❌ "+esc(err.Error()))
		return
	}
	b.reply(m, "🗑 Удалил:\n"+line)
}
