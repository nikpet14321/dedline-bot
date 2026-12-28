package bot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

// mark — отметка: за сколько до срока напомнить. name подставляется после «за».
type mark struct {
	key   string
	d     time.Duration
	title string
	name  string
}

// allMarks — все отметки, от ранних к срочным. В группе владелец включает любые, см. settings.go.
var allMarks = []mark{
	{"14d", 14 * 24 * time.Hour, "Осталось 2 недели", "14 дней"},
	{"7d", 7 * 24 * time.Hour, "Осталась неделя", "7 дней"},
	{"3d", 3 * 24 * time.Hour, "Осталось 3 дня", "3 дня"},
	{"2d", 2 * 24 * time.Hour, "Осталось 2 дня", "2 дня"},
	{"1d", 24 * time.Hour, "Остался 1 день", "1 день"},
	{"12h", 12 * time.Hour, "Осталось 12 часов", "12 часов"},
	{"3h", 3 * time.Hour, "Осталось 3 часа", "3 часа"},
	{"1h", time.Hour, "Остался 1 час", "1 час"},
}

// extraMark — отметки, которых в группе нет, пока владелец их не включит.
var extraMark = map[string]bool{"14d": true, "2d": true, "12h": true}

// reminders — отметки для личных дедлайнов и личных уведомлений. Их порядок менять нельзя:
// в Notify.Sent записаны номера.
var reminders = slices.DeleteFunc(slices.Clone(allMarks), func(m mark) bool { return extraMark[m.key] })

// urgentReminder — напоминания, которые приходят и в тихие часы.
var urgentReminder = map[string]bool{"3h": true, "1h": true}

// markPassed отмечает уже наступившие пороги, чтобы не слать по ним напоминания задним числом.
func markPassed(d *storage.Deadline, now time.Time) {
	if d.Sent == nil {
		d.Sent = map[string]bool{}
	}
	left := time.Unix(d.Time, 0).Sub(now)
	for _, r := range allMarks {
		if left <= r.d {
			d.Sent[r.key] = true
		}
	}
}

// ---------- сессия и ошибки ----------

// handleErr разбирает ошибку проверки: протухшая сессия или обычная ошибка.
func (b *Bot) handleErr(ctx context.Context, key string, err error) {
	if errors.Is(err, sdo.ErrSessionExpired) {
		// Сначала пробуем сами зайти заново через SSO — тогда писать владельцу не о чем.
		if b.tryRelogin(ctx) {
			b.triggerCheck() // повторить проверки уже с новой сессией
			return
		}
		var notify bool
		b.store.Update(func(s *storage.State) {
			notify = !s.SessionDead
			s.SessionDead = true
			if notify {
				s.Week.SessionLost++
			}
		})
		if notify {
			log.Printf("[%s] сессия СДО истекла", key)
			b.sendAdminKB(ctx, "⚠️ <b>Сессия СДО истекла.</b>\n\n"+cookieHelp+
				"\n\nПока сессии нет, напоминания идут по уже известным дедлайнам, но новые задания я не увижу.",
				keyboard(row(tgbotapi.NewInlineKeyboardButtonURL("🔑 Открыть СДО", b.cfg.SDOURL))))
		}
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	var streak int
	b.store.Update(func(s *storage.State) {
		s.ErrorStreak[key]++
		streak = s.ErrorStreak[key]
		s.Week.Errors[key]++
		s.LastErrors[key] = err.Error()
	})
	log.Printf("[%s] ошибка (%d раз подряд): %v", key, streak, err)
	// Разовые сбои сети (СДО тормозит, техработы) не стоят сообщения — пишем, только если ошибка держится.
	if streak == errorsBeforeAlert {
		b.sendAdmin(ctx, fmt.Sprintf("⚠️ Проверка «%s» не проходит уже %d раза подряд:\n<code>%s</code>\nНапишу, когда починится.",
			key, streak, esc(err.Error())))
	}
}

const errorsBeforeAlert = 3

// clearErr вызывается после успешной проверки.
func (b *Bot) clearErr(ctx context.Context, key string, sdoOK bool) {
	var hadErr, wasDead bool
	b.store.Update(func(s *storage.State) {
		hadErr = s.ErrorStreak[key] >= errorsBeforeAlert // админу писали об ошибке
		delete(s.LastErrors, key)
		delete(s.ErrorStreak, key)
		s.Week.Checks[key]++
		if sdoOK {
			wasDead = s.SessionDead
			s.SessionDead = false
			if v := b.sdo.Session(); v != "" {
				s.MoodleSession = v // Moodle мог обновить cookie
			}
		}
	})
	if hadErr {
		b.sendAdmin(ctx, fmt.Sprintf("✅ Проверка «%s» снова работает.", key))
	}
	if wasDead {
		b.sendAdmin(ctx, "✅ Сессия СДО снова работает.")
	}
}

func (b *Bot) hasSession() bool {
	return b.sdo.Session() != ""
}

// ---------- дедлайны ----------

func (b *Bot) checkDeadlines(ctx context.Context) {
	b.housekeeping(ctx)        // отложенное с ночи, резервная копия, недельный отчёт
	defer b.updatePinned(ctx)  // закреплённый список в группе
	defer b.sendReminders(ctx) // напоминания идут даже если СДО сейчас недоступна

	if !b.hasSession() {
		b.handleErr(ctx, "дедлайны", sdo.ErrSessionExpired)
		return
	}
	loc := b.cfg.Location
	now := b.now()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	windowEnd := first.AddDate(0, b.cfg.MonthsAhead, 0)

	fetched := map[string]*storage.Deadline{}
	for i := 0; i < b.cfg.MonthsAhead; i++ {
		m := first.AddDate(0, i, 0)
		events, err := b.sdo.MonthEvents(ctx, m.Year(), m.Month())
		if err != nil {
			b.handleErr(ctx, "дедлайны", err)
			return
		}
		for _, e := range events {
			if !sdo.IsDeadline(e) {
				continue
			}
			name := e.ActivityName
			if name == "" {
				name = e.Name
			}
			course := ""
			if e.Course != nil {
				course = sdo.ShortCourseName(e.Course.FullName)
			}
			id := strconv.FormatInt(e.ID, 10)
			fetched[id] = &storage.Deadline{
				ID: e.ID, Name: name, Kind: e.EventType, Course: course,
				URL: e.URL, Time: e.TimeStart, Sent: map[string]bool{},
			}
		}
	}

	type move struct {
		d       *storage.Deadline
		oldTime int64
	}
	var added []*storage.Deadline
	var moved []move
	var removed []*storage.Deadline
	var firstRun bool
	var total int

	b.store.Update(func(s *storage.State) {
		s.LastDeadlineCheck = now
		firstRun = !s.DeadlinesInit

		for id, nd := range fetched {
			od, ok := s.Deadlines[id]
			if !ok {
				markPassed(nd, now)
				s.Deadlines[id] = nd
				if !firstRun && nd.Time > now.Unix() {
					added = append(added, nd)
				}
				continue
			}
			od.Name, od.Course, od.URL, od.Kind = nd.Name, nd.Course, nd.URL, nd.Kind
			if od.Time != nd.Time {
				old := od.Time
				od.Time = nd.Time
				od.Sent = map[string]bool{}
				markPassed(od, now)
				if !firstRun && nd.Time > now.Unix() {
					moved = append(moved, move{od, old})
				}
			}
		}
		for id, od := range s.Deadlines {
			if _, ok := fetched[id]; ok {
				continue
			}
			if od.Kind == manualKind { // своих дедлайнов в СДО и не должно быть — чистим только давно прошедшие
				if od.Time < now.Add(-48*time.Hour).Unix() {
					s.KeepPast(*od)
					delete(s.Deadlines, id)
				}
				continue
			}
			switch {
			case od.Time < now.Add(-48*time.Hour).Unix():
				s.KeepPast(*od)
				delete(s.Deadlines, id) // давно прошёл — чистим
			case od.Time > now.Unix() && od.Time < windowEnd.Unix():
				removed = append(removed, od) // был в календаре, а теперь пропал
				delete(s.Deadlines, id)
			}
		}
		s.DeadlinesInit = true
		s.Week.NewDeadlines += len(added)
		s.Week.Moved += len(moved)
		s.Week.Removed += len(removed)
		for _, d := range s.Deadlines {
			if d.Time > now.Unix() {
				total++
			}
		}
	})
	b.store.View(func(*storage.State) { // дальше работаем с копиями: метки «как сдавать» обновляются при каждой записи
		for i, d := range added {
			c := *d
			added[i] = &c
		}
		for i, m := range moved {
			c := *m.d
			moved[i].d = &c
		}
	})
	b.clearErr(ctx, "дедлайны", true)

	if firstRun {
		b.sendAdmin(ctx, fmt.Sprintf("✅ СДО подключена. Вижу ближайших дедлайнов: %d. Дальше буду писать в чат группы о новых заданиях и напоминать о сроках.", total))
		return
	}

	if b.muted(muteNew) {
		added = nil
	}
	if b.muted(muteMoved) {
		moved = nil
	}
	if len(added) > compactAdded {
		sortDeadlines(added)
		text := fmt.Sprintf("🆕 <b>Новые задания в СДО (%d)</b>\n\n%s\n\n%s", len(added), courseSummary(added, loc), compactTail)
		b.postGroup(ctx, text, notifyKeyboard(added, loc))
	} else if len(added) > 0 {
		sortDeadlines(added)
		var sb strings.Builder
		sb.WriteString("🆕 <b>Новое задание в СДО</b>\n\n")
		if len(added) > 1 {
			sb.Reset()
			fmt.Fprintf(&sb, "🆕 <b>Новые задания в СДО (%d)</b>\n\n", len(added))
		}
		for _, d := range added {
			sb.WriteString(deadlineLine(d, loc, now) + "\n")
		}
		b.postGroup(ctx, sb.String(), notifyKeyboard(added, loc))
	}
	if len(moved) > compactMoved {
		var ds []*storage.Deadline
		for _, m := range moved {
			ds = append(ds, m.d)
		}
		sortDeadlines(ds)
		text := fmt.Sprintf("📅 <b>Перенесены сроки (%d)</b>\n\n%s\n\n%s", len(ds), courseSummary(ds, loc), compactTail)
		b.postGroup(ctx, text, notifyKeyboard(ds, loc))
	} else if len(moved) > 0 {
		sort.Slice(moved, func(i, j int) bool { return moved[i].d.Time < moved[j].d.Time })
		var sb strings.Builder
		sb.WriteString("📅 <b>Перенесён срок</b>\n\n")
		var ds []*storage.Deadline
		for _, m := range moved {
			fmt.Fprintf(&sb, "%s\n   было: %s\n", deadlineLine(m.d, loc, now), shortDate(time.Unix(m.oldTime, 0).In(loc)))
			ds = append(ds, m.d)
		}
		b.postGroup(ctx, sb.String(), notifyKeyboard(ds, loc))
	}
	if len(removed) > 0 {
		sortDeadlines(removed)
		var sb strings.Builder
		sb.WriteString("🗑 <b>Пропали из календаря СДО</b> (удалены, скрыты или перенесены далеко):\n\n")
		for _, d := range removed {
			sb.WriteString(deadlineLine(d, loc, now) + "\n")
		}
		b.noticeOwner(ctx, tellRemoved, sb.String(), nil)
	}
}

type reminderItem struct {
	d     storage.Deadline
	title string
	order int
}

// takeReminders выбирает дедлайны, о которых пора напомнить, и отмечает это. Вызывать под блокировкой состояния.
//
// marks — какие отметки включены. Наступившие выключенные тоже отмечаем: иначе после включения пришли бы старые.
// Об очных работах не напоминаем, их отметки тоже ставим: метку могут поменять. Напоминания, для которых hold вернул true (ночь), не отмечаем — они уйдут утром с актуальным «осталось».
func takeReminders(ds map[string]*storage.Deadline, marks []mark, now time.Time, hold func(key string) bool) []reminderItem {
	var items []reminderItem
	for _, d := range ds {
		left := time.Unix(d.Time, 0).Sub(now)
		if left <= 0 {
			continue
		}
		if noRemind(d) {
			markPassed(d, now)
			continue
		}
		key := "" // самая «срочная» наступившая отметка из включённых
		for _, m := range marks {
			if left <= m.d {
				key = m.key
			}
		}
		if key != "" && hold(key) {
			continue
		}
		if key != "" && !d.Sent[key] {
			// Напоминание могло задержаться, поэтому в заголовке — сколько осталось на самом деле.
			i := len(allMarks) - 1
			for left > allMarks[i].d {
				i--
			}
			items = append(items, reminderItem{*d, allMarks[i].title, i})
		}
		markPassed(d, now)
	}
	sortReminders(items)
	return items
}

func sortReminders(items []reminderItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].order != items[j].order {
			return items[i].order > items[j].order // сначала самые срочные
		}
		return items[i].d.Time < items[j].d.Time
	})
}

func reminderMessage(head string, items []reminderItem, loc *time.Location, now time.Time) (string, *tgbotapi.InlineKeyboardMarkup) {
	var sb strings.Builder
	sb.WriteString("⏰ <b>" + head + "</b>\n")
	last := ""
	var ds []*storage.Deadline
	for _, it := range items {
		if it.title != last {
			last = it.title
			fmt.Fprintf(&sb, "\n<b>%s:</b>\n", it.title)
		}
		d := it.d
		sb.WriteString(deadlineLine(&d, loc, now) + "\n")
		ds = append(ds, &d)
	}
	return sb.String(), notifyKeyboard(ds, loc)
}

// sendReminders напоминает об общих дедлайнах в чат группы (по отметкам, которые включил владелец),
// о личных — в личку тому, кто их добавил, по всем отметкам из reminders.
func (b *Bot) sendReminders(ctx context.Context) {
	loc := b.cfg.Location
	now := b.now()
	var shared []reminderItem
	personal := map[int64][]reminderItem{}
	b.store.Update(func(s *storage.State) {
		quiet := b.quietAt(now)
		shared = takeReminders(s.Deadlines, b.groupMarks(), now, func(key string) bool {
			return quiet && b.groupID() != 0 && !b.urgentAtNight(key)
		})
		if b.muted(muteRemind) { // отметки всё равно ставим, чтобы после включения не пришли старые
			shared = nil
		}
		s.Week.Reminders += len(shared)
		for _, it := range takeReminders(s.Personal, reminders, now, func(key string) bool { return quiet && !urgentReminder[key] }) {
			if !isClosed(s.Closed[it.d.OwnerID], &it.d) {
				personal[it.d.OwnerID] = append(personal[it.d.OwnerID], it)
			}
		}
		for key, d := range s.Personal {
			if d.Time < now.Add(-48*time.Hour).Unix() {
				delete(s.Personal, key) // давно прошёл — чистим
			}
		}
		cleanClosed(s, now)
	})
	if len(shared) > 0 {
		text, kb := reminderMessage("Напоминание о дедлайнах", shared, loc, now)
		b.sendGroupKB(ctx, text, kb)
	}
	for id, items := range personal {
		text, kb := reminderMessage("Напоминание о личных дедлайнах", items, loc, now)
		kb.InlineKeyboard = append(kb.InlineKeyboard, closeRow(items))
		b.sendKB(ctx, id, text, kb) // мимо ленты событий: её видят все
	}
	b.sendNotify(ctx, now)
}

// notifyKeyboard — ссылки на задания из уведомления и кнопка со всеми дедлайнами.
func notifyKeyboard(ds []*storage.Deadline, loc *time.Location) *tgbotapi.InlineKeyboardMarkup {
	rows := deadlineButtons(ds, loc, 6)
	rows = append(rows, row(btn("📋 Все дедлайны", "dl")))
	return keyboard(rows...)
}

// ---------- курсы ----------

func (b *Bot) checkCourses(ctx context.Context) {
	if !b.hasSession() {
		return // о сессии уже предупредила проверка дедлайнов
	}
	courses, err := b.sdo.Courses(ctx)
	if err != nil {
		b.handleErr(ctx, "курсы", err)
		return
	}
	if len(courses) == 0 {
		return
	}

	snap := map[string]*storage.Course{}
	for i, c := range courses {
		if i > 0 {
			select { // не долбим СДО: пауза между страницами курсов (тоже со случайным разбросом)
			case <-ctx.Done():
				return
			case <-time.After(b.jitter(2 * time.Second)):
			}
		}
		acts, err := b.sdo.CourseActivities(ctx, c.ID)
		if err != nil {
			if errors.Is(err, sdo.ErrSessionExpired) {
				b.handleErr(ctx, "курсы", err)
				return
			}
			log.Printf("курс %d: %v", c.ID, err)
			continue
		}
		id := strconv.FormatInt(c.ID, 10)
		snap[id] = &storage.Course{ID: c.ID, Name: sdo.ShortCourseName(c.FullName), URL: c.ViewURL, Activities: acts}
	}

	var msgs []string
	b.store.Update(func(s *storage.State) {
		s.LastCoursesCheck = time.Now()
		firstRun := !s.CoursesInit
		for id, nc := range snap {
			oc, ok := s.Courses[id]
			s.Courses[id] = nc
			if firstRun {
				continue
			}
			if !ok {
				msgs = append(msgs, fmt.Sprintf("📚 Новый курс: <a href=\"%s\">%s</a> (элементов: %d)", esc(nc.URL), esc(nc.Name), len(nc.Activities)))
				continue
			}
			if diff := diffActivities(oc.Activities, nc.Activities); diff != "" {
				msgs = append(msgs, fmt.Sprintf("📚 <a href=\"%s\"><b>%s</b></a>\n%s", esc(nc.URL), esc(nc.Name), diff))
			}
		}
		s.CoursesInit = true
		s.Week.CourseChanges += len(msgs)
	})
	b.clearErr(ctx, "курсы", true)

	if len(msgs) > 0 {
		sort.Strings(msgs)
		b.noticeOwner(ctx, tellCourses, "🔔 <b>Изменения в курсах СДО</b>\n\n"+strings.Join(msgs, "\n\n"), nil)
	}
}

func actLine(a storage.Activity) string {
	name := esc(a.Name)
	if a.URL != "" {
		name = fmt.Sprintf(`<a href="%s">%s</a>`, esc(a.URL), name)
	}
	s := sdo.TypeName(a.Type) + " «" + name + "»"
	if a.Section != "" {
		s += " — раздел «" + esc(a.Section) + "»"
	}
	return s
}

func diffActivities(old, cur map[string]storage.Activity) string {
	var lines []string
	for id, n := range cur {
		o, ok := old[id]
		switch {
		case !ok:
			lines = append(lines, "➕ "+actLine(n))
		case o.Name != n.Name:
			lines = append(lines, fmt.Sprintf("✏️ %s «%s» → «%s»", sdo.TypeName(n.Type), esc(o.Name), esc(n.Name)))
		case o.Section != n.Section:
			lines = append(lines, fmt.Sprintf("↔️ %s перенесено из «%s» в «%s»", actLine(n), esc(o.Section), esc(n.Section)))
		}
	}
	for id, o := range old {
		if _, ok := cur[id]; !ok {
			lines = append(lines, "➖ удалено/скрыто: "+actLine(o))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// ---------- расписание ----------

func (b *Bot) checkSchedule(ctx context.Context) {
	group := b.cfg.ScheduleGroup
	if group == "" {
		return
	}
	var groupID int
	b.store.View(func(s *storage.State) {
		if strings.EqualFold(s.ScheduleGroupName, group) {
			groupID = s.ScheduleGroupID
		}
	})
	if groupID == 0 {
		id, title, err := b.sched.FindGroup(ctx, group)
		if err != nil {
			b.handleErr(ctx, "расписание", err)
			return
		}
		groupID = id
		b.store.Update(func(s *storage.State) {
			s.ScheduleGroupID, s.ScheduleGroupName = id, title
			s.ScheduleInit = false
			s.Lessons = map[string]storage.Lesson{}
		})
	}

	cal, err := b.sched.Fetch(ctx, groupID)
	if err != nil {
		b.handleErr(ctx, "расписание", err)
		return
	}
	lessons := cal.Lessons

	var changes []string
	var firstRun bool
	var skipped bool
	var oldLessons map[string]storage.Lesson
	b.store.Update(func(s *storage.State) {
		s.LastScheduleCheck = time.Now()
		// Пустой ответ при непустом старом расписании — скорее всего сбой на сайте, а не отмена всех пар.
		if len(lessons) == 0 && len(s.Lessons) > 0 {
			skipped = true
			return
		}
		firstRun = !s.ScheduleInit
		if !firstRun {
			changes = schedule.Diff(s.Lessons, lessons, b.cfg.Location)
			oldLessons = s.Lessons
			s.Week.ScheduleChanges += len(changes)
		}
		s.Lessons = lessons
		s.ScheduleWeeks = cal.Weeks
		s.ScheduleInit = true
	})
	if skipped {
		log.Printf("расписание: пришёл пустой ответ, пропускаю")
		return
	}
	b.clearErr(ctx, "расписание", false)

	if firstRun {
		b.sendAdmin(ctx, fmt.Sprintf("✅ Расписание группы %s загружено (пар в семестре: %d). Буду писать, если что-то поменяется.", esc(group), len(lessons)))
		return
	}
	if len(changes) == 0 {
		return
	}
	// Группе — только ближайшие дни; полный список — владельцу.
	if b.groupID() != 0 && !b.muted(muteSchedule) {
		if text, kb := b.scheduleGroupNotice(oldLessons, lessons); text != "" {
			b.postGroup(ctx, text, kb)
		}
	}
	const maxShown = 25
	head := fmt.Sprintf("🗓 <b>Изменения в расписании %s</b> (%d)\n\n", esc(group), len(changes))
	if len(changes) > maxShown {
		head += fmt.Sprintf("Изменений много — показываю первые %d. Полное расписание: https://schedule-of.mirea.ru/?s=1_%d\n\n", maxShown, groupID)
		changes = changes[:maxShown]
	}
	monday := mondayOf(time.Now().In(b.cfg.Location))
	b.noticeOwner(ctx, tellSchedule, head+strings.Join(changes, "\n\n"), keyboard(row(
		btn("📅 Эта неделя", "w:"+monday.Format(dateKey)),
		btn("Следующая ▶️", "w:"+monday.AddDate(0, 0, 7).Format(dateKey)),
	)))
}

// Если изменений много, в группу уходит сводка по курсам, а подробности — в закрепе и /deadlines.
const (
	compactAdded = 5 // больше стольких новых заданий за раз — сводкой
	compactMoved = 3 // больше стольких переносов за раз — сводкой
	compactTail  = "Все сроки — по /deadlines."
)

// courseSummary — «• Физика: 5 заданий, ближайший срок — пн 21.12 23:59» по каждому курсу.
func courseSummary(ds []*storage.Deadline, loc *time.Location) string {
	type group struct {
		course string
		n      int
		first  int64
	}
	byCourse := map[string]*group{}
	var order []*group
	for _, d := range ds {
		c := d.Course
		if c == "" {
			c = "Без курса"
		}
		g, ok := byCourse[c]
		if !ok {
			g = &group{course: c, first: d.Time}
			byCourse[c] = g
			order = append(order, g)
		}
		g.n++
		if d.Time < g.first {
			g.first = d.Time
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].first < order[j].first })
	var lines []string
	for _, g := range order {
		lines = append(lines, fmt.Sprintf("• <b>%s</b>: %d %s, ближайший срок — %s", esc(g.course), g.n,
			plural(g.n, "задание", "задания", "заданий"), shortDate(time.Unix(g.first, 0).In(loc))))
	}
	return strings.Join(lines, "\n")
}
