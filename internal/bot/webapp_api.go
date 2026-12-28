package bot

// Данные для приложения. Берутся из того же состояния, что и ответы на команды.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

// ---------- общее состояние: дедлайны, сессия, права ----------

type deadlineDTO struct {
	Key      string `json:"key"`
	N        int    `json:"n,omitempty"` // номер своего дедлайна
	Name     string `json:"name"`
	Course   string `json:"course"`
	Kind     string `json:"kind"`
	KindText string `json:"kindText"`
	URL      string `json:"url,omitempty"`
	Time     int64  `json:"time"`
	Day      string `json:"day"` // 20261225
	Clock    string `json:"clock"`
	AddedBy  string `json:"addedBy,omitempty"`
	Personal bool   `json:"personal,omitempty"` // видит только этот человек
	CanEdit  bool   `json:"canEdit,omitempty"`
	Closed   bool   `json:"closed,omitempty"` // человек закрыл его у себя
	NoDM     bool   `json:"noDM,omitempty"`   // напоминания не дойдут: человек не нажал «Старт» в личке

	Place     string      `json:"place,omitempty"` // как сдавать: campus, home, both; пусто — не указано
	PlaceNote string      `json:"placeNote,omitempty"`
	Work      string      `json:"work,omitempty"`    // вид работы: practice, control…
	Chances   []chanceDTO `json:"chances,omitempty"` // последние пары до срока, если сдавать лично
	NoClass   bool        `json:"noClass,omitempty"` // сдавать лично, а пар до срока больше нет
}

func (b *Bot) deadlineDTO(d *storage.Deadline, userID int64) deadlineDTO {
	t := time.Unix(d.Time, 0).In(b.cfg.Location)
	out := deadlineDTO{Key: strconv.FormatInt(d.ID, 10), Name: d.Name, Course: d.Course, Kind: d.Kind,
		KindText: kindText(d.Kind), URL: d.URL, Time: d.Time, Day: t.Format(dateKey), Clock: t.Format("15:04"), AddedBy: d.AddedBy,
		Place: d.Place, PlaceNote: d.PlaceNote, Work: workOf(d)}
	if d.Kind == manualKind || d.Kind == personalKind {
		out.N = int(-d.ID)
		out.Personal = d.Kind == personalKind
		out.KindText = map[bool]string{true: "личный дедлайн", false: "общий дедлайн"}[out.Personal]
		out.CanEdit = b.canEditManual(d, userID)
	}
	return out
}

type examDTO struct {
	Day   string `json:"day"`
	Start int64  `json:"start"`
	Clock string `json:"clock"`
	lessonDTO
}

type sessionDTO struct {
	Running bool   `json:"running"`
	Days    int    `json:"days"` // до начала, а если уже идёт — до конца (включая сегодня)
	From    string `json:"from"`
	To      string `json:"to"`
}

func (b *Bot) sessionDTO(weeks []storage.WeekMark, now time.Time) *sessionDTO {
	s, e, ok := sessionSpan(weeks, b.cfg.Location, now)
	if !ok {
		return nil
	}
	out := &sessionDTO{From: s.Format(dateKey), To: e.AddDate(0, 0, -1).Format(dateKey)}
	target := s
	if !s.After(now) {
		out.Running, target = true, e
	}
	out.Days = int(target.Sub(startOfDay(now)).Hours() / 24)
	return out
}

func (b *Bot) apiState(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	now := b.now()
	loc := b.cfg.Location
	deadlines := []deadlineDTO{}
	list := append(b.futureDeadlines(), b.personalDeadlines(u.ID)...)
	sortDeadlines(list)
	names := !slices.ContainsFunc(list, func(d *storage.Deadline) bool { return d.AddedBy != "" }) || b.showNames(u.ID)
	closed := b.closedOf(u.ID)
	for _, d := range list {
		x := b.deadlineDTO(d, u.ID)
		x.Closed = isClosed(closed, d)
		if !names { // кто добавил, видят только участники группы
			x.AddedBy = ""
		}
		deadlines = append(deadlines, x)
	}
	lessons, weeks := b.scheduleData()
	for i, d := range list {
		if inPerson(d.Place) && d.Time > now.Unix() {
			cs, none := lastChances(lessons, d, now, loc)
			deadlines[i].NoClass = none
			for _, c := range cs {
				deadlines[i].Chances = append(deadlines[i].Chances, c.dto())
			}
		}
	}
	exams := []examDTO{}
	for _, o := range upcomingControls(lessons, now, loc, examsHorizon) {
		exams = append(exams, examDTO{Day: o.Start.Format(dateKey), Start: o.Start.Unix(), Clock: o.Start.Format("15:04"), lessonDTO: newLessonDTO(o.Lesson)})
	}
	var dead bool
	var checked time.Time
	var group string
	unread, inbox := 0, 0 // ответы, которых человек не видел, и обращения, которые ждут владельца
	b.store.View(func(s *storage.State) {
		for _, t := range s.Tickets {
			if t.UserID == u.ID && t.Unread {
				unread++
			}
			if t.Wait && b.isAdminID(u.ID) {
				inbox++
			}
		}
		dead, checked, group = s.SessionDead, s.LastDeadlineCheck, s.ScheduleGroupName
	})
	if group == "" {
		group = b.cfg.ScheduleGroup
	}
	// Две недели расписания сразу: приложению не нужен второй запрос, чтобы показать первый экран.
	days := scheduleDays(lessons, weeks, startOfDay(now), stateDays, loc)
	return map[string]any{
		"days":      days,
		"loaded":    len(lessons) > 0,
		"user":      map[string]any{"id": u.ID, "name": u.FirstName, "admin": b.isAdminID(u.ID), "editor": b.isEditorID(u.ID)},
		"unread":    unread,
		"inbox":     inbox,
		"group":     group,
		"bot":       b.botName(),
		"donate":    b.prefs().Donate,
		"version":   version,
		"built":     built,
		"tz":        loc.String(),
		"now":       now.Unix(),
		"sdoURL":    b.cfg.SDOURL,
		"sdoDead":   dead || !b.hasSession(),
		"checkedAt": unixOrZero(checked),
		"reminders": marksDTO(reminders),      // для личных дедлайнов
		"marks":     marksDTO(b.groupMarks()), // для общих
		"night":     b.nightMarks(),
		"examWhen":  b.examWhen(),
		"schedDays": b.scheduleDays(),
		"ai":        b.aiOn(),
		"askLimit":  b.askLimitOf(u.ID),
		"askLeft":   b.quotaOf(u.ID, askKind, b.askLimitOf(u.ID)).left,
		"saidLimit": b.parseLimitOf(u.ID),
		"saidLeft":  b.quotaOf(u.ID, parseKind, b.parseLimitOf(u.ID)).left,
		"ruleLimit": b.editorLimit(),
		"ruleLeft":  b.quotaOf(u.ID, ruleKind, b.editorLimit()).left,
		"quiet":     b.quietText(),
		"muted":     b.mutedKinds(),
		"deadlines": deadlines,
		"exams":     exams,
		"session":   b.sessionDTO(weeks, now),
	}, nil
}

func marksDTO(marks []mark) []map[string]any {
	list := []map[string]any{}
	for _, m := range marks {
		list = append(list, map[string]any{"title": "За " + m.name, "sec": int(m.d.Seconds())})
	}
	return list
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (b *Bot) quietText() string {
	from, to := b.quietHours()
	if from == to {
		return ""
	}
	return fmt.Sprintf("%02d:%02d–%02d:%02d", from/60, from%60, to/60, to%60)
}

// ---------- расписание ----------

type lessonDTO struct {
	Kind     string   `json:"type"` // для цвета: lecture, practice, lab, self, control, other
	TypeName string   `json:"typeName"`
	Title    string   `json:"title"`
	Location string   `json:"location,omitempty"`
	Teacher  string   `json:"teacher,omitempty"`
	Groups   []string `json:"groups,omitempty"` // только в расписании преподавателя
}

func newLessonDTO(l storage.Lesson) lessonDTO {
	t, title := splitType(l)
	kind := "other"
	switch {
	case isControl(l):
		kind = "control"
	case t.name == "лекция":
		kind = "lecture"
	case t.name == "практика":
		kind = "practice"
	case t.name == "лабораторная":
		kind = "lab"
	case t.name == "самостоятельная работа":
		kind = "self"
	}
	return lessonDTO{Kind: kind, TypeName: t.name, Title: title, Location: l.Location, Teacher: l.Teacher, Groups: l.Groups}
}

type blockDTO struct {
	Pairs   string      `json:"pairs"` // «2–3 пары», пусто — нестандартное время
	Short   string      `json:"short"` // «2–3»
	Count   int         `json:"count"`
	Start   int64       `json:"start"`
	End     int64       `json:"end"`
	From    string      `json:"from"`
	To      string      `json:"to"`
	Lessons []lessonDTO `json:"lessons"`
}

type dayDTO struct {
	Day    string     `json:"day"`
	Week   string     `json:"week,omitempty"` // «17 неделя», «Сессия»
	Blocks []blockDTO `json:"blocks"`
}

const (
	maxScheduleDays = 42
	stateDays       = 14 // сколько дней расписания отдаём сразу вместе с состоянием
)

func newDayDTO(day time.Time, weeks []storage.WeekMark, occ []schedule.Occurrence) dayDTO {
	d := dayDTO{Day: day.Format(dateKey), Week: schedule.WeekTitle(weeks, day), Blocks: []blockDTO{}}
	for _, bl := range buildBlocks(occ) {
		x := blockDTO{Pairs: bl.pairsLabel(false), Short: bl.pairsLabel(true), Count: bl.count(), Start: bl.start.Unix(), End: bl.end.Unix(),
			From: bl.start.Format("15:04"), To: bl.end.Format("15:04")}
		for _, l := range bl.lessons {
			x.Lessons = append(x.Lessons, newLessonDTO(l))
		}
		d.Blocks = append(d.Blocks, x)
	}
	return d
}

func scheduleDays(lessons map[string]storage.Lesson, weeks []storage.WeekMark, from time.Time, n int, loc *time.Location) []dayDTO {
	days := make([]dayDTO, 0, n)
	for i := 0; i < n; i++ {
		day := from.AddDate(0, 0, i)
		days = append(days, newDayDTO(day, weeks, schedule.LessonsOn(lessons, day, loc)))
	}
	return days
}

// dayRange читает из запроса, какие дни показать.
func (b *Bot) dayRange(r *http.Request) (time.Time, int, error) {
	from, err := time.ParseInLocation(dateKey, r.URL.Query().Get("from"), b.cfg.Location)
	if err != nil {
		return time.Time{}, 0, apiErr{http.StatusBadRequest, "Не понял дату."}
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("days"))
	return from, min(max(n, 1), maxScheduleDays), nil
}

func (b *Bot) apiSchedule(_ context.Context, r *http.Request, _ webapp.User) (any, error) {
	from, n, err := b.dayRange(r)
	if err != nil {
		return nil, err
	}
	lessons, weeks := b.scheduleData()
	return map[string]any{"loaded": len(lessons) > 0, "days": scheduleDays(lessons, weeks, from, n, b.cfg.Location)}, nil
}

// ---------- свои дедлайны ----------

const (
	maxNameLen   = 200
	maxCourseLen = maxFileSubject
)

// deadlineInput читает и проверяет форму дедлайна из приложения.
func (b *Bot) deadlineInput(r *http.Request) (when time.Time, course, name string, shared bool, err error) {
	var in struct {
		Date   string `json:"date"` // 2026-12-25
		Clock  string `json:"clock"`
		Course string `json:"course"`
		Name   string `json:"name"`
		Shared bool   `json:"shared"` // для всей группы; при правке не важно
	}
	if err := readJSON(r, &in); err != nil {
		return when, "", "", false, err
	}
	bad := func(msg string) (time.Time, string, string, bool, error) {
		return time.Time{}, "", "", false, apiErr{http.StatusBadRequest, msg}
	}
	name, course = clean(in.Name), clean(in.Course)
	if in.Clock == "" {
		in.Clock = "23:59"
	}
	when, err = time.ParseInLocation("2006-01-02 15:04", in.Date+" "+in.Clock, b.cfg.Location)
	now := b.now()
	switch {
	case name == "":
		return bad("Напиши, что нужно сделать.")
	case utf8.RuneCountInString(name) > maxNameLen:
		return bad(fmt.Sprintf("Слишком длинное название: можно до %d символов.", maxNameLen))
	case utf8.RuneCountInString(course) > maxCourseLen:
		return bad(fmt.Sprintf("Слишком длинное название предмета: можно до %d символов.", maxCourseLen))
	case err != nil:
		return bad("Проверь дату и время.")
	case !when.After(now):
		return bad("Этот срок уже прошёл.")
	case when.After(now.AddDate(2, 0, 0)):
		return bad("Срок слишком далеко: проверь год.")
	}
	return when, course, name, in.Shared, nil
}

func (b *Bot) apiAddDeadline(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	when, course, name, shared, err := b.deadlineInput(r)
	if err != nil {
		return nil, err
	}
	if shared && !b.isEditorID(u.ID) {
		return nil, apiErr{http.StatusForbidden, "Общие дедлайны добавляют только " + editorsOnly + "."}
	}
	d, err := b.saveManual(when, course, name, tgUser(u), shared)
	if errors.Is(err, errTooMany) {
		return nil, apiErr{http.StatusConflict, capitalize(err.Error()) + "."}
	}
	if err != nil {
		return nil, err
	}
	if shared {
		b.announceManual(ctx, &d)
		b.updatePinned(ctx)
	}
	out := b.deadlineDTO(&d, u.ID)
	out.NoDM = !shared && !b.canWriteTo(u.ID)
	return out, nil
}

// canWriteTo — может ли бот писать человеку в личку. Кто не нажимал «Старт», тому Telegram писать
// не даёт, и напоминания о личных дедлайнах не дойдут.
func (b *Bot) canWriteTo(id int64) bool {
	if b.api == nil {
		return true
	}
	_, err := b.api.Request(tgbotapi.NewChatAction(id, tgbotapi.ChatTyping))
	var te *tgbotapi.Error
	return !errors.As(err, &te) || te.Code != http.StatusForbidden && te.Code != http.StatusBadRequest
}

func (b *Bot) apiEditDeadline(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n <= 0 {
		return nil, apiErr{http.StatusBadRequest, "Непонятный номер дедлайна."}
	}
	when, course, name, _, err := b.deadlineInput(r)
	if err != nil {
		return nil, err
	}
	if course == "" { // предмет в форме стёрли
		course = noCourse
	}
	d, err := b.editManual(ctx, n, when, course, name, tgUser(u), u.ID, true)
	if err != nil {
		return nil, manualErr(err)
	}
	return b.deadlineDTO(&d, u.ID), nil
}

func (b *Bot) apiDeleteDeadline(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n <= 0 {
		return nil, apiErr{http.StatusBadRequest, "Непонятный номер дедлайна."}
	}
	if _, err := b.removeManual(ctx, n, tgUser(u), u.ID, true); err != nil {
		return nil, manualErr(err)
	}
	return map[string]bool{"ok": true}, nil
}

func manualErr(err error) error {
	code := http.StatusNotFound
	if errors.Is(err, errSharedEdit) {
		code = http.StatusForbidden
	}
	return apiErr{code, strings.TrimSuffix(capitalize(err.Error()), ".") + "."}
}

func tgUser(u webapp.User) *tgbotapi.User {
	return &tgbotapi.User{ID: u.ID, FirstName: u.FirstName, LastName: u.LastName, UserName: u.UserName}
}

// showNames — показывать ли в приложении, кто что добавил: имена видят только участники группы.
// Если Telegram отвечает медленно, приложение открывается без имён, а не ждёт его.
func (b *Bot) showNames(id int64) bool {
	ok := make(chan bool, 1)
	go func() { ok <- b.memberProblem(id) == "" }()
	select {
	case yes := <-ok:
		return yes
	case <-time.After(namesWait):
		return false
	}
}

const namesWait = 2 * time.Second

// ---------- лента ----------

// feedNameRe — где в сообщениях группы стоит имя: «(добавил(а) Аня)» в конце заголовка и строка «Прислал(а) Аня».
var feedNameRe = regexp.MustCompile(`(?m) \((?:добавил|изменил|удалил)\(а\) .*\)$|\n*^Прислал\(а\) .*$`)

func (b *Bot) apiFeed(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	admin, names := b.isAdminID(u.ID), b.showNames(u.ID)
	items := []map[string]any{}
	b.store.View(func(s *storage.State) {
		for i := len(s.Feed) - 1; i >= 0; i-- {
			f := s.Feed[i]
			if f.Admin && !admin {
				continue
			}
			text := f.Text
			if !names {
				text = feedNameRe.ReplaceAllString(text, "")
			}
			items = append(items, map[string]any{"at": f.At.Unix(), "html": text, "admin": f.Admin})
		}
	})
	return map[string]any{"items": items}, nil
}

// ---------- владельцу: оценки, курсы, уведомления ----------

type gradeDTO struct {
	Name  string `json:"name"`
	Grade string `json:"grade,omitempty"` // пусто — оценки ещё нет
	Max   string `json:"max,omitempty"`
	URL   string `json:"url,omitempty"`
	Total bool   `json:"total,omitempty"`
}

// gradeMax — верхняя граница диапазона «0–20».
func gradeMax(r string) string {
	r = strings.ReplaceAll(r, "–", "-")
	if i := strings.LastIndex(r, "-"); i >= 0 {
		return strings.TrimSpace(r[i+1:])
	}
	return ""
}

// idLess сравнивает числовые id из СДО: у более новых элементов они больше.
func idLess(a, b string) bool {
	x, _ := strconv.ParseInt(a, 10, 64)
	y, _ := strconv.ParseInt(b, 10, 64)
	if x != y {
		return x < y
	}
	return a < b
}

func (b *Bot) apiGrades(context.Context, *http.Request, webapp.User) (any, error) {
	type course struct {
		Name  string     `json:"name"`
		URL   string     `json:"url"`
		Items []gradeDTO `json:"items"`
	}
	courses := []course{}
	var checked time.Time
	b.store.View(func(s *storage.State) {
		checked = s.LastGradesCheck
		for id, items := range s.Grades {
			if len(items) == 0 {
				continue
			}
			c := course{Name: "Курс " + id, URL: b.cfg.SDOURL + "/grade/report/user/index.php?id=" + id}
			if sc := s.Courses[id]; sc != nil {
				c.Name = sc.Name
			}
			ids := make([]string, 0, len(items))
			for k := range items {
				ids = append(ids, k)
			}
			sort.Slice(ids, func(i, j int) bool {
				if a, z := items[ids[i]].Total, items[ids[j]].Total; a != z {
					return z // итоги — в конце
				}
				return idLess(ids[i], ids[j])
			})
			for _, k := range ids {
				it := items[k]
				g := gradeDTO{Name: it.Name, Max: gradeMax(it.Range), URL: it.URL, Total: it.Total}
				if hasGrade(it.Grade) {
					g.Grade = it.Grade
				}
				c.Items = append(c.Items, g)
			}
			courses = append(courses, c)
		}
	})
	sort.Slice(courses, func(i, j int) bool { return courses[i].Name < courses[j].Name })
	return map[string]any{"courses": courses, "checkedAt": unixOrZero(checked)}, nil
}

func (b *Bot) apiCourses(context.Context, *http.Request, webapp.User) (any, error) {
	type activity struct {
		Name string `json:"name"`
		Type string `json:"type"`
		URL  string `json:"url,omitempty"`
	}
	type section struct {
		Name  string     `json:"name"`
		Items []activity `json:"items"`
	}
	type course struct {
		Name     string    `json:"name"`
		URL      string    `json:"url"`
		Count    int       `json:"count"`
		Sections []section `json:"sections"`
	}
	courses := []course{}
	var checked time.Time
	b.store.View(func(s *storage.State) {
		checked = s.LastCoursesCheck
		for _, sc := range s.Courses {
			c := course{Name: sc.Name, URL: sc.URL, Count: len(sc.Activities), Sections: []section{}}
			ids := make([]string, 0, len(sc.Activities))
			for k := range sc.Activities {
				ids = append(ids, k)
			}
			sort.Slice(ids, func(i, j int) bool { return idLess(ids[i], ids[j]) })
			at := map[string]int{}
			for _, k := range ids {
				a := sc.Activities[k]
				i, ok := at[a.Section]
				if !ok {
					i = len(c.Sections)
					at[a.Section] = i
					c.Sections = append(c.Sections, section{Name: a.Section})
				}
				c.Sections[i].Items = append(c.Sections[i].Items, activity{a.Name, sdo.TypeName(a.Type), a.URL})
			}
			courses = append(courses, c)
		}
	})
	sort.Slice(courses, func(i, j int) bool { return courses[i].Name < courses[j].Name })
	return map[string]any{"courses": courses, "checkedAt": unixOrZero(checked)}, nil
}

// apiNotifications читает «колокольчик» СДО прямо сейчас (в состоянии бот хранит только последний номер).
func (b *Bot) apiNotifications(ctx context.Context, _ *http.Request, _ webapp.User) (any, error) {
	noSession := apiErr{http.StatusServiceUnavailable, "Нет доступа к СДО. Обнови сессию в разделе «Доступ к СДО»."}
	if !b.sdoUsable() {
		return nil, noSession
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	list, err := b.sdo.Notifications(ctx, 30)
	if errors.Is(err, sdo.ErrSessionExpired) {
		b.triggerCheck() // пусть обычная проверка перезайдёт через SSO или предупредит владельца
		return nil, noSession
	}
	if err != nil {
		return nil, apiErr{http.StatusBadGateway, "СДО не ответила. Попробуй ещё раз чуть позже."}
	}
	items := []map[string]any{}
	for _, n := range list {
		subject, text := clean(plainText(n.Subject)), clean(plainText(n.SmallMessage))
		if text == "" {
			text = clean(plainText(n.FullMessage))
		}
		if text == subject {
			text = ""
		}
		items = append(items, map[string]any{"at": n.TimeCreated, "subject": subject, "text": cutRunes(text, 500),
			"url": n.ContextURL, "reminder": sdo.IsReminderNotification(n)})
	}
	return map[string]any{"items": items}, nil
}

// ---------- владельцу: статус и действия ----------

type statusRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Tone  string `json:"tone,omitempty"` // ok, bad
}

type statusGroup struct {
	Title string      `json:"title"`
	Rows  []statusRow `json:"rows"`
}

func (b *Bot) apiStatus(context.Context, *http.Request, webapp.User) (any, error) {
	loc := b.cfg.Location
	now := b.now()
	at := func(t time.Time) string {
		if t.IsZero() {
			return "ещё не было"
		}
		return t.In(loc).Format("02.01 15:04")
	}
	// Проверка, которой нет заметно дольше обычного, — повод посмотреть, что случилось.
	checked := func(label string, t time.Time, every time.Duration) statusRow {
		r := statusRow{label, at(t), ""}
		if !t.IsZero() && now.Sub(t) > max(3*every, time.Hour) {
			r.Tone = "bad"
		}
		return r
	}
	copies := statusRow{"Резервная копия", "ещё нет", ""}
	if names := b.store.Backups(); len(names) > 0 {
		last := names[len(names)-1]
		copies.Value = fmt.Sprintf("%s, всего %d", backupDate(last), len(names))
		if backupOld(last, now) {
			copies.Tone = "bad"
		}
	}
	var groups []statusGroup
	b.store.View(func(s *storage.State) {
		sess := statusRow{"Сессия СДО", "работает", "ok"}
		if !b.hasSession() {
			sess = statusRow{"Сессия СДО", "не задана", "bad"}
		} else if s.SessionDead {
			sess = statusRow{"Сессия СДО", "истекла", "bad"}
		}
		sso := statusRow{"Автоперезаход", "не подключён", ""}
		if b.sdo.SSO() != "" {
			sso = statusRow{"Автоперезаход", "включён", "ok"}
			if s.SSODead {
				sso = statusRow{"Автоперезаход", "сессия SSO истекла", "bad"}
			}
		}
		accessRows := []statusRow{sso}
		if exp := sdo.SSOExpiry(b.sdo.SSO()); !exp.IsZero() && !s.SSODead {
			accessRows = append(accessRows, statusRow{"SSO действует до", at(exp), ""})
		}
		if !s.LastRelogin.IsZero() {
			accessRows = append(accessRows, statusRow{"Последний перезаход", at(s.LastRelogin), ""})
		}

		future, acts := 0, 0
		for _, d := range s.Deadlines {
			if d.Time > now.Unix() {
				future++
			}
		}
		for _, c := range s.Courses {
			acts += len(c.Activities)
		}
		checks := []statusRow{
			{fmt.Sprintf("Дедлайны · впереди %d", future), at(s.LastDeadlineCheck), ""}, // оценка этой проверки – в «Главном»
			checked(fmt.Sprintf("Курсы · %d, элементов %d", len(s.Courses), acts), s.LastCoursesCheck, b.cfg.CoursesInterval),
			checked(fmt.Sprintf("Оценки · курсов %d", len(s.Grades)), s.LastGradesCheck, b.cfg.GradesInterval),
			checked(fmt.Sprintf("Расписание · пар %d", len(s.Lessons)), s.LastScheduleCheck, b.cfg.ScheduleInterval),
		}

		chat := []statusRow{{"ID чата группы", "не задан", "bad"}}
		if b.groupID() != 0 {
			pin := statusRow{"Закреп", "ещё не создан", ""}
			if s.PinnedID != 0 && s.PinnedChat == b.groupID() {
				pin = statusRow{"Закреп", "обновляется", "ok"}
				if s.PinWarned {
					pin = statusRow{"Закреп", "нет права закреплять", "bad"}
				}
			}
			topic := "общий чат"
			if s.TopicID != 0 && s.TopicChat == b.groupID() {
				if topic = s.TopicName; topic == "" {
					topic = "№" + strconv.Itoa(s.TopicID)
				}
			}
			chat = []statusRow{{"ID чата группы", strconv.FormatInt(b.groupID(), 10), ""}, {"Тема", topic, ""}, pin}
		}
		if q := b.quietText(); q != "" {
			chat = append(chat, statusRow{"Тихие часы", q, ""}, statusRow{"Отложено до утра", strconv.Itoa(len(s.Queued)), ""})
		}

		work := []statusRow{}
		if !b.started.IsZero() {
			work = append(work, statusRow{"Без перезапуска", humanLeft(now.Sub(b.started)), ""})
		}
		if s.LastDownFrom.IsZero() {
			work = append(work, statusRow{"Последний перерыв", "не было", ""})
		} else {
			work = append(work, statusRow{"Последний перерыв", downSpan(s.LastDownFrom, s.LastDownTo, loc), ""})
		}

		aiSum, aiRows := b.aiStatus(s)
		top := statusGroup{"Главное", []statusRow{sess, checked("Проверка СДО", s.LastDeadlineCheck, b.cfg.DeadlineInterval), aiSum, copies}}
		groups = []statusGroup{{"Доступ", accessRows}, {"Последние проверки", checks}}
		if len(aiRows) > 0 {
			groups = append(groups, statusGroup{"На что ушли запросы к ИИ", aiRows})
		}
		groups = append(groups, statusGroup{"Чат группы", chat}, statusGroup{"Работа бота", work})
		if len(s.LastErrors) > 0 {
			var rows []statusRow
			for k, v := range s.LastErrors {
				rows = append(rows, statusRow{k, v, "bad"})
			}
			sort.Slice(rows, func(i, j int) bool { return rows[i].Label < rows[j].Label })
			groups = append([]statusGroup{{"Ошибки", rows}}, groups...)
		}
		groups = append([]statusGroup{top}, groups...)
	})
	return map[string]any{"groups": groups}, nil
}

// apiReport — недельный отчёт на текущий момент; счётчики не сбрасывает.
func (b *Bot) apiReport(context.Context, *http.Request, webapp.User) (any, error) {
	now := b.now()
	var week storage.WeekStats
	b.store.View(func(s *storage.State) {
		week = s.Week
		week.Checks, week.Errors = maps.Clone(s.Week.Checks), maps.Clone(s.Week.Errors)
		if week.Since.IsZero() {
			week.Since = s.LastWeeklyReport
		}
	})
	if week.Since.IsZero() {
		week.Since = now
	}
	return map[string]string{"html": b.weeklyReportText(week, now)}, nil
}

func (b *Bot) apiCheck(context.Context, *http.Request, webapp.User) (any, error) {
	b.triggerCheck()
	return map[string]string{"html": "Проверка запущена. Обычно занимает пару минут."}, nil
}

// result превращает ответ для чата в ответ API: успех — сообщение, неудача — ошибка.
func result(text string, ok bool) (any, error) {
	if !ok {
		return nil, apiErr{http.StatusUnprocessableEntity, plainText(text)}
	}
	return map[string]string{"html": text}, nil
}

func (b *Bot) apiPin(ctx context.Context, _ *http.Request, _ webapp.User) (any, error) {
	return result(b.repin(ctx))
}

func (b *Bot) apiCookie(ctx context.Context, r *http.Request, _ webapp.User) (any, error) {
	var in struct {
		Value string `json:"value"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	value := normSession(in.Value)
	if value == "" {
		return nil, apiErr{http.StatusBadRequest, "Вставь значение cookie MoodleSession."}
	}
	if problem := b.applyCookie(ctx, value); problem != "" {
		return result(problem, false)
	}
	return result("✅ Сессия СДО работает. Запускаю проверку.", true)
}

func (b *Bot) apiSSO(ctx context.Context, r *http.Request, _ webapp.User) (any, error) {
	var in struct {
		Value string `json:"value"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	value := sdo.ParseSSOValue(in.Value)
	if value == "" {
		return nil, apiErr{http.StatusBadRequest, "Вставь значение cookie KEYCLOAK_IDENTITY."}
	}
	return result(b.applySSO(ctx, value))
}

// ---------- поддержка и предложка ----------

type ticketMsgDTO struct {
	From  string `json:"from"`
	Text  string `json:"text"`
	At    int64  `json:"at"`
	Photo bool   `json:"photo,omitempty"` // картинка грузится отдельно: tickets/<id>/photo/<номер сообщения>
	// Стикер; Photo говорит, есть ли у него картинка.
	Sticker bool   `json:"sticker,omitempty"`
	Emoji   string `json:"emoji,omitempty"`
}

type ticketDTO struct {
	ID       int            `json:"id"`
	Num      int            `json:"num"`
	Kind     string         `json:"kind"`
	Mine     bool           `json:"mine"`
	Author   string         `json:"author,omitempty"` // пусто — анонимно
	Status   string         `json:"status,omitempty"`
	Wait     bool           `json:"wait,omitempty"`
	Human    bool           `json:"human,omitempty"`
	Unread   bool           `json:"unread,omitempty"`
	NoDM     bool           `json:"noDM,omitempty"`     // ответ владельца не дошёл в личку
	Archived bool           `json:"archived,omitempty"` // это и следующее видит только владелец
	Deleted  bool           `json:"deleted,omitempty"`
	Poll     bool           `json:"poll,omitempty"` // идёт голосование группы
	Votes    int            `json:"votes,omitempty"`
	Updated  int64          `json:"updated"`
	Msgs     []ticketMsgDTO `json:"msgs"`
}

func newTicketDTO(t *storage.Ticket, viewer int64) ticketDTO {
	out := ticketDTO{ID: t.ID, Num: t.Num, Kind: t.Kind, Mine: t.UserID == viewer, Author: t.Author, Status: t.Status, Wait: t.Wait, Human: t.Human,
		Unread: t.Unread && t.UserID == viewer, Updated: t.Updated.Unix()}
	if t.Author == "" {
		out.Mine = false // по этой пометке можно было бы узнать автора анонимной идеи
	}
	if pollOpen(t) {
		out.Poll, out.Votes = true, len(t.Poll.Votes)
	}
	for _, m := range t.Msgs {
		d := ticketMsgDTO{From: m.From, Text: m.Text, At: m.At.Unix(), Photo: msgPic(m) != ""}
		if m.Sticker != nil {
			d.Sticker, d.Emoji = true, m.Sticker.Emoji
		}
		out.Msgs = append(out.Msgs, d)
	}
	return out
}

// ownerTicket — обращение глазами владельца: ещё видно, что оно в архиве или удалено автором.
func ownerTicket(t *storage.Ticket, viewer int64) ticketDTO {
	d := newTicketDTO(t, viewer)
	d.Archived, d.Deleted = t.Archived, t.Deleted
	return d
}

// apiTickets отдаёт обращения человека, а владельцу — ещё и все остальные. Открытое приложение спрашивает
// каждые несколько секунд, поэтому присылает прошлую версию списка: если она та же, ответ короткий.
func (b *Bot) apiTickets(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	mine, all := []ticketDTO{}, []ticketDTO{}
	admin, rev := b.isAdminID(u.ID), ""
	b.store.View(func(s *storage.State) {
		if rev = ticketsRev(s, u.ID, admin); rev == r.URL.Query().Get("rev") {
			return
		}
		for i := len(s.Tickets) - 1; i >= 0; i-- {
			t := s.Tickets[i]
			if owns(t, u.ID) {
				d := newTicketDTO(t, u.ID)
				d.Mine = true
				mine = append(mine, d)
			}
			if admin {
				all = append(all, ownerTicket(t, u.ID))
			}
		}
	})
	if rev == r.URL.Query().Get("rev") {
		return map[string]any{"same": true}, nil
	}
	return map[string]any{"rev": rev, "mine": mine, "all": all, "ai": b.aiOn(), "maxText": maxTicketText}, nil
}

// ticketsRev — версия списка обращений, которые видит человек. Меняется от любого сообщения, статуса и прочтения.
func ticketsRev(s *storage.State, user int64, admin bool) string {
	n, unread, last := 0, 0, int64(0)
	for _, t := range s.Tickets {
		if !owns(t, user) && !admin {
			continue
		}
		n++
		if t.UserID == user && t.Unread {
			unread++
		}
		last = max(last, t.Updated.UnixNano())
	}
	return fmt.Sprintf("%d-%d-%d", n, unread, last)
}

func (b *Bot) apiOpenTicket(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		Kind  string `json:"kind"`
		Text  string `json:"text"`
		Anon  bool   `json:"anon"`
		Photo string `json:"photo"` // base64
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	msg, err := appSaid(in.Text, in.Photo)
	if err != nil {
		return nil, err
	}
	t, err := b.openTicket(ctx, in.Kind, tgUser(u), in.Anon, msg)
	if err == nil {
		t, err = b.answerTicket(ctx, t.ID)
	}
	return ownTicket(t, u.ID, err)
}

// appSaid собирает сообщение из приложения. Картинку загрузит uploadShot, когда понятно, что сообщение примут.
func appSaid(text, photo string) (said, error) {
	data, err := readPhoto(photo)
	return said{text: text, data: data}, err
}

func ownTicket(t *storage.Ticket, user int64, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	d := newTicketDTO(t, user)
	d.Mine = t.UserID == user
	return d, nil
}

func (b *Bot) apiTicketDo(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return nil, apiErr{http.StatusBadRequest, "Непонятный номер обращения."}
	}
	t, err := b.ticket(id)
	if err != nil || !owns(t, u.ID) && !b.isAdminID(u.ID) { // до чтения запроса: в нём может быть картинка
		return nil, errNoTicket
	}
	if r.PathValue("do") != "reply" {
		r.Body = http.MaxBytesReader(nil, r.Body, maxBody)
	}
	var in struct {
		Text   string `json:"text"`
		Status string `json:"status"`
		Photo  string `json:"photo"` // base64
		Owner  bool   `json:"owner"` // отвечает владелец, а не автор
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	switch r.PathValue("do") {
	case "reply":
		if in.Owner && !b.isAdminID(u.ID) || !in.Owner && !owns(t, u.ID) {
			return nil, errNoTicket
		}
		msg, err := appSaid(in.Text, in.Photo)
		if err != nil {
			return nil, err
		}
		if in.Owner {
			t, delivered, err := b.ownerReply(id, msg)
			if err != nil {
				return nil, err
			}
			d := ownerTicket(t, u.ID)
			d.NoDM = !delivered
			return d, nil
		}
		if t, err = b.userReply(ctx, u.ID, id, msg); err == nil {
			t, err = b.answerTicket(ctx, id)
		}
		return ownTicket(t, u.ID, err)
	case "publish", "unpublish":
		if r.PathValue("do") == "publish" {
			t, err = b.publishIdea(ctx, id, u.ID, in.Text)
		} else {
			t, err = b.closePoll(id, u.ID)
		}
		if err != nil {
			return nil, err
		}
		return ownerTicket(t, u.ID), nil
	case "human":
		t, err = b.askHuman(ctx, id, u.ID)
	case "sticker":
		if t.Deleted {
			return nil, apiErr{http.StatusConflict, "Автор удалил это обращение, ответить уже нельзя."}
		}
		if err := b.askSticker(t, u.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "status":
		if t, err = b.setTicketStatus(id, u.ID, in.Status); err == nil && in.Owner {
			return ownerTicket(t, u.ID), nil
		}
	case "delete":
		if err := b.deleteTicket(id, u.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "archive", "restore":
		if t, err = b.archiveTicket(id, u.ID, r.PathValue("do") == "archive"); err != nil {
			return nil, err
		}
		return ownerTicket(t, u.ID), nil
	case "seen":
		b.seenTicket(id, u.ID)
		return map[string]any{"ok": true}, nil
	default:
		return nil, apiErr{http.StatusNotFound, "Нет такого запроса."}
	}
	return ownTicket(t, u.ID, err)
}
