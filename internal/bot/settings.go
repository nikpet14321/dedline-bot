package bot

// Настройки, которые владелец меняет в приложении: староста и зам, тихие часы, что и когда писать в группу
// и ему самому, лимиты ИИ, ссылка на Boosty. Они важнее значений из .env и действуют сразу, без перезапуска.
// Токенов, cookie и ключей здесь быть не должно.

import (
	"context"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/config"
	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const (
	muteNew      = "new"
	muteMoved    = "moved"
	muteRemind   = "remind"
	muteExams    = "exams"
	muteSchedule = "schedule"
	muteManual   = "manual"
	muteClass    = "class"

	tellGrades   = "my_grades"
	tellCourses  = "my_courses"
	tellBell     = "my_bell"
	tellSchedule = "my_schedule"
	tellRemoved  = "my_removed"
	tellReport   = "my_report"
	tellDown     = "my_down"

	maxEditors    = 20
	maxUserLimit  = 200  // больше обращений к ИИ на человека в день не поставить
	maxGroupLimit = 2000 // и на всю группу

	defScheduleDays = 2 // сегодня и завтра
)

type msgKind struct{ id, title, text string }

// groupKinds — виды сообщений в группу, которые можно выключить.
var groupKinds = []msgKind{
	{muteNew, "Новые задания", "Когда в СДО появилось задание или тест"},
	{muteMoved, "Переносы сроков", "Когда преподаватель сдвинул срок в СДО"},
	{muteManual, "Дедлайны от старосты", "Когда общий дедлайн добавили, изменили или удалили"},
	{muteRemind, "Напоминания о дедлайнах", ""},
	{muteClass, "Последняя пара перед сроком", "Накануне, если работу сдают лично. Сначала выключено"},
	{muteExams, "Зачёты и экзамены", ""},
	{muteSchedule, "Изменения расписания", ""},
}

// ownerKinds — что бот пишет владельцу в личку и что можно выключить. О потере доступа к СДО и ошибках
// бот пишет всегда: без этого он перестанет работать незаметно.
var ownerKinds = []msgKind{
	{tellGrades, "Оценки", "Когда в СДО поставили или изменили оценку"},
	{tellCourses, "Изменения в курсах", "Новые и удалённые материалы в СДО"},
	{tellBell, "Уведомления СДО", "То, что приходит в колокольчик"},
	{tellSchedule, "Все изменения расписания", "На весь семестр, а не только на ближайшие дни"},
	{tellRemoved, "Пропавшие дедлайны", "Когда задание исчезло из календаря СДО"},
	{tellReport, "Отчёт за неделю", "По воскресеньям в 20:00"},
	{tellDown, "Перерывы в работе", "Когда бот снова заработал после паузы"},
}

// Что предлагает приложение. Сервер принимает любые часы и дни из этих списков, а лимиты — в пределах max….
var (
	examHours    = []int{7, 8, 9, 10, 12, 15, 18}
	scheduleSpan = []int{1, 2, 3, 7}
	userLimits   = []int{3, 5, 10, 20, 50}
	editorLimits = []int{10, 20, 30, 50, 100}
	groupLimits  = []int{50, 100, 200, 500}
)

func (b *Bot) loadSettings() {
	b.store.View(func(s *storage.State) { b.applySettings(s.Settings) })
}

func (b *Bot) applySettings(s storage.Settings) { b.settings.Store(&s) }

func (b *Bot) prefs() storage.Settings {
	if p := b.settings.Load(); p != nil {
		return *p
	}
	return storage.Settings{}
}

const roleHead = "head"

// roles — роли тех, у кого есть права старосты. Староста один, замов может быть несколько.
var roles = []struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}{{roleHead, "Староста"}, {"deputy", "Зам. Старосты"}, {"deputy2", "Зам. Зам. Старосты"}}

// roleOrder — место роли в списке; не выбранная — последняя.
func roleOrder(id string) int {
	for i, r := range roles {
		if r.ID == id {
			return i
		}
	}
	return len(roles)
}

// withRole ставит человеку роль. Прежний староста остаётся в списке без роли.
func withRole(list []storage.Editor, id int64, role string) []storage.Editor {
	list = slices.Clone(list)
	for i := range list {
		if list[i].ID == id {
			list[i].Role = role
		} else if role == roleHead && list[i].Role == roleHead {
			list[i].Role = ""
		}
	}
	return list
}

// head — староста. false — эту роль ещё никому не дали.
func (b *Bot) head() (storage.Editor, bool) {
	list := b.editors()
	if i := slices.IndexFunc(list, func(e storage.Editor) bool { return e.Role == roleHead }); i >= 0 {
		return list[i], true
	}
	return storage.Editor{}, false
}

// editors — староста и зам: из приложения, а если там не меняли, то из .env.
func (b *Bot) editors() []storage.Editor {
	if p := b.prefs().Editors; p != nil {
		return *p
	}
	list := make([]storage.Editor, 0, len(b.cfg.Editors))
	for _, id := range b.cfg.Editors {
		list = append(list, storage.Editor{ID: id})
	}
	return list
}

func (b *Bot) quietHours() (from, to int) {
	if q := b.prefs().Quiet; q != nil {
		return q[0], q[1]
	}
	return b.cfg.QuietFrom, b.cfg.QuietTo
}

// offByDefault — виды сообщений, которые сначала выключены.
var offByDefault = map[string]bool{muteClass: true}

// muted — владелец выключил такие сообщения в группу.
func (b *Bot) muted(kind string) bool {
	if off, ok := b.prefs().Muted[kind]; ok {
		return off
	}
	return offByDefault[kind]
}

// mutedKinds — что владелец выключил сам. Выключенное с самого начала сюда не входит.
func (b *Bot) mutedKinds() []string {
	list := []string{}
	for _, k := range groupKinds {
		if b.muted(k.id) && !offByDefault[k.id] {
			list = append(list, k.id)
		}
	}
	return list
}

// ---------- за сколько напоминать ----------

func (b *Bot) markOn(key string) bool {
	if on, ok := b.prefs().Marks[key]; ok {
		return on
	}
	return !extraMark[key]
}

// groupMarks — отметки, по которым бот напоминает в группе, от ранних к срочным.
func (b *Bot) groupMarks() []mark {
	return slices.DeleteFunc(slices.Clone(allMarks), func(m mark) bool { return !b.markOn(m.key) })
}

// urgentAtNight — такое напоминание уходит в группу и в тихие часы.
func (b *Bot) urgentAtNight(key string) bool { return urgentReminder[key] && !b.prefs().NightSilent }

// nightMarks — «3 часа и 1 час»: какие напоминания приходят в группу в тихие часы. Пусто — никакие.
func (b *Bot) nightMarks() string {
	return joinAnd(markTitles(slices.DeleteFunc(b.groupMarks(), func(m mark) bool { return !b.urgentAtNight(m.key) })))
}

func markTitles(marks []mark) (names []string) {
	for _, m := range marks {
		names = append(names, m.name)
	}
	return names
}

func joinAnd(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " и " + list[len(list)-1]
}

// remindWhen — «за 7 дней, 3 дня, 1 день, 3 часа и 1 час».
func (b *Bot) remindWhen() string { return "за " + joinAnd(markTitles(b.groupMarks())) }

func (b *Bot) examMarkOn(days int) bool {
	if on, ok := b.prefs().ExamMarks[days]; ok {
		return on
	}
	return !extraExamMark[days]
}

func examMarkName(days int) string {
	if days == 1 {
		return "накануне"
	}
	return daysWord(days)
}

// examWhen — «за 7 дней, 3 дня и накануне».
func (b *Bot) examWhen() string {
	var names []string
	for _, d := range examMarks {
		if b.examMarkOn(d) {
			names = append(names, examMarkName(d))
		}
	}
	if len(names) == 1 && b.examMarkOn(1) {
		return names[0]
	}
	return "за " + joinAnd(names)
}

func orDefault(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

func (b *Bot) examHour() int     { return orDefault(b.prefs().ExamHour, examRemindHour) }
func (b *Bot) scheduleDays() int { return orDefault(b.prefs().ScheduleDays, defScheduleDays) }
func (b *Bot) askLimit() int     { return orDefault(b.prefs().AskLimit, maxAskedPerDay) }
func (b *Bot) parseLimit() int   { return orDefault(b.prefs().ParseLimit, maxParsedPerDay) }
func (b *Bot) editorLimit() int  { return orDefault(b.prefs().EditorLimit, maxEditorPerDay) }
func (b *Bot) aiLimit() int      { return orDefault(b.prefs().AILimit, b.cfg.AIDailyLimit) }

// askLimitOf и parseLimitOf — лимиты одного человека: у владельца, старосты и зама они выше.
func (b *Bot) askLimitOf(id int64) int   { return b.raised(id, b.askLimit()) }
func (b *Bot) parseLimitOf(id int64) int { return b.raised(id, b.parseLimit()) }

func (b *Bot) raised(id int64, limit int) int {
	if b.isEditorID(id) {
		return max(limit, b.editorLimit())
	}
	return limit
}

// spanText — на какие дни бот пишет группе об изменениях расписания.
func spanText(days int) string {
	switch days {
	case 1:
		return "только на сегодня"
	case 2:
		return "только на сегодня и завтра"
	}
	return "на ближайшие " + daysWord(days)
}

// kindInfo описывает вид сообщений; у некоторых описание зависит от настроек.
func (b *Bot) kindInfo(k msgKind) string {
	switch k.id {
	case muteRemind:
		return capitalize(b.remindWhen())
	case muteExams:
		return capitalize(b.examWhen())
	case muteSchedule:
		return capitalize(spanText(b.scheduleDays()))
	}
	return k.text
}

// groupHelp — что приходит в чат группы, для /help. Выключенного там нет.
func (b *Bot) groupHelp() string {
	var parts []string
	for _, p := range [][2]string{{muteNew, "новые задания"}, {muteMoved, "переносы сроков"}, {muteRemind, "напоминания о дедлайнах " + b.remindWhen()}} {
		if !b.muted(p[0]) {
			parts = append(parts, p[1])
		}
	}
	text := ""
	if len(parts) > 0 {
		text = "В чат группы приходят " + joinAnd(parts) + "."
	}
	if !b.muted(muteExams) {
		text = strings.TrimSpace(text + " О зачётах и экзаменах бот напоминает в чате группы " + b.examWhen() + ".")
	}
	if text == "" {
		return ""
	}
	return text + "\n\n"
}

// ---------- сохранение ----------

// saveSettings меняет настройки. fn получает копию: старые списки могут читать прямо сейчас.
func (b *Bot) saveSettings(fn func(s *storage.Settings)) error {
	return b.store.Update(func(s *storage.State) {
		next := s.Settings
		next.Muted, next.Marks, next.ExamMarks = maps.Clone(next.Muted), maps.Clone(next.Marks), maps.Clone(next.ExamMarks)
		fn(&next)
		s.Settings = next
		b.applySettings(next)
	})
}

// ---------- поддержка автора ----------

var boostyPath = regexp.MustCompile(`^/[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9_-]+)*$`)

// boostyLink приводит ссылку к виду https://boosty.to/имя. Кнопку видит вся группа, поэтому другие сайты
// не подходят. Пустая строка — убрать кнопку.
func boostyLink(s string) (string, bool) {
	if s = strings.TrimSpace(s); s == "" {
		return "", true
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil {
		return "", false
	}
	host, path := strings.ToLower(u.Host), strings.TrimRight(u.Path, "/")
	if host != "boosty.to" && host != "www.boosty.to" || len(path) > 200 || !boostyPath.MatchString(path) {
		return "", false
	}
	return "https://boosty.to" + path, true // хвост после «?» — только метки, откуда пришли
}

// ---------- приложение ----------

type personDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
}

func (b *Bot) apiSettings(context.Context, *http.Request, webapp.User) (any, error) {
	p := b.prefs()
	from, to := b.quietHours()
	list := func(kinds []msgKind) []map[string]any {
		out := []map[string]any{}
		for _, k := range kinds {
			out = append(out, map[string]any{"id": k.id, "title": k.title, "text": b.kindInfo(k), "on": !b.muted(k.id)})
		}
		return out
	}
	marks, examList := []map[string]any{}, []map[string]any{}
	for _, m := range allMarks {
		marks = append(marks, map[string]any{"key": m.key, "title": m.name, "on": b.markOn(m.key)})
	}
	for _, d := range examMarks {
		examList = append(examList, map[string]any{"key": d, "title": capitalize(examMarkName(d)), "on": b.examMarkOn(d)})
	}
	var aiInfo any // ИИ не настроен в .env — и менять нечего
	if b.ai != nil {
		aiInfo = map[string]any{"on": b.aiOn(), "limits": []map[string]any{
			{"key": "ask", "title": "Вопросов на человека в день", "choice": newChoice(b.askLimit(), userLimits)},
			{"key": "parse", "title": "Дедлайнов обычным текстом на человека в день", "choice": newChoice(b.parseLimit(), userLimits)},
			{"key": "editor", "title": "Тебе, старосте и заму: каждого вида запросов в день", "choice": newChoice(b.editorLimit(), editorLimits)},
			{"key": "group", "title": "Всего обращений на группу в день", "choice": newChoice(b.aiLimit(), groupLimits)},
		}}
	}
	people := []personDTO{}
	for _, e := range b.editors() {
		if e.Name == "" { // из .env известен только номер
			e.Name, _ = b.memberName(e.ID)
		}
		people = append(people, personDTO{e.ID, e.Name, e.Role})
	}
	slices.SortStableFunc(people, func(x, y personDTO) int { return roleOrder(x.Role) - roleOrder(y.Role) })
	return map[string]any{
		"editors": people, "roles": roles, "suggest": b.suggestEditors(),
		"quietOn": from != to, "from": clockText(from), "to": clockText(to),
		"kinds": list(groupKinds), "owner": list(ownerKinds),
		"marks": marks, "examMarks": examList, "night": !p.NightSilent,
		"examHour": newChoice(b.examHour(), examHours), "scheduleDays": newChoice(b.scheduleDays(), scheduleSpan),
		"ai": aiInfo, "donate": p.Donate, "changed": !reflect.DeepEqual(p, storage.Settings{}),
	}, nil
}

// choice — текущее значение и варианты для кнопок. Своё значение (например, из .env) тоже видно среди вариантов.
type choice struct {
	Value   int   `json:"value"`
	Options []int `json:"options"`
}

func newChoice(v int, options []int) choice {
	if !slices.Contains(options, v) {
		options = append(slices.Clone(options), v)
		slices.Sort(options)
	}
	return choice{v, options}
}

// setOverride запоминает отметку, только если она отличается от обычной.
func setOverride[K comparable](m map[K]bool, key K, on, def bool) map[K]bool {
	delete(m, key)
	if on != def {
		if m == nil {
			m = map[K]bool{}
		}
		m[key] = on
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func clockText(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// memberName спрашивает у Telegram имя участника группы. false — такого в группе нет.
func (b *Bot) memberName(id int64) (string, bool) {
	if b.groupID() == 0 {
		return "", false
	}
	cm, err := b.api.GetChatMember(tgbotapi.GetChatMemberConfig{ChatConfigWithUser: tgbotapi.ChatConfigWithUser{ChatID: b.groupID(), UserID: id}})
	if err != nil || cm.HasLeft() || cm.WasKicked() {
		return "", false
	}
	return userName(cm.User), true
}

// suggestEditors — админы группы, которых ещё нет в списке. Всех участников Telegram ботам не показывает.
func (b *Bot) suggestEditors() []personDTO {
	list := []personDTO{}
	if b.groupID() == 0 {
		return list
	}
	admins, err := b.api.GetChatAdministrators(tgbotapi.ChatAdministratorsConfig{ChatConfig: tgbotapi.ChatConfig{ChatID: b.groupID()}})
	if err != nil {
		log.Printf("настройки: не удалось узнать админов группы: %v", err)
		return list
	}
	for _, a := range admins {
		if a.User != nil && !a.User.IsBot && !b.isEditorID(a.User.ID) {
			list = append(list, personDTO{ID: a.User.ID, Name: userName(a.User)})
		}
	}
	return list
}

// override — что записать в настройки: обычное значение не храним.
func override(v, def int) int {
	if v == def {
		return 0
	}
	return v
}

// apiSaveSettings меняет что-то одно и возвращает все настройки заново.
func (b *Bot) apiSaveSettings(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		Quiet *string         `json:"quiet"` // «23:00-08:00» или «off»
		Kinds map[string]bool `json:"kinds"` // вид сообщений → включён, и в группу, и владельцу
		Add   string          `json:"add"`   // Telegram ID нового старосты или зама
		Drop  int64           `json:"drop"`
		Who   int64           `json:"who"`   // кому из них сменить роль
		Role  string          `json:"role"`  // роль для add и who, см. roles
		Reset bool            `json:"reset"` // вернуть всё как было вначале

		Mark     string `json:"mark"`     // отметка дедлайнов: "7d"
		ExamMark int    `json:"examMark"` // отметка экзаменов: за сколько дней
		Set      bool   `json:"set"`      // включить mark или examMark

		Night        *bool  `json:"night"` // срочные напоминания в тихие часы
		ExamHour     *int   `json:"examHour"`
		ScheduleDays *int   `json:"scheduleDays"`
		AI           *bool  `json:"ai"`
		Limit        string `json:"limit"` // ask, parse, editor или group
		Value        int    `json:"value"`

		Donate *string `json:"donate"` // страница на Boosty; пусто — убрать кнопку
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	bad := func(msg string) (any, error) { return nil, apiErr{http.StatusBadRequest, msg} }
	if in.Role != "" && roleOrder(in.Role) == len(roles) {
		return bad("Такой роли нет.")
	}
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	var change func(s *storage.Settings)
	switch {
	case in.Reset:
		change = func(s *storage.Settings) { *s = storage.Settings{} }
	case in.Quiet != nil:
		from, to, err := config.ParseQuietHours(*in.Quiet)
		if err != nil {
			return bad("Проверь время тихих часов.")
		}
		if *in.Quiet != "off" && from == to {
			return bad("Начало и конец тихих часов совпадают. Чтобы их убрать, нажми переключатель.")
		}
		change = func(s *storage.Settings) { s.Quiet = &[2]int{from, to} }
	case len(in.Kinds) > 0:
		change = func(s *storage.Settings) {
			for _, k := range slices.Concat(groupKinds, ownerKinds) {
				if on, given := in.Kinds[k.id]; given {
					s.Muted = setOverride(s.Muted, k.id, !on, offByDefault[k.id])
				}
			}
		}
	case in.Mark != "":
		if !slices.ContainsFunc(allMarks, func(m mark) bool { return m.key == in.Mark }) {
			return bad("Такой отметки нет.")
		}
		if left := b.groupMarks(); !in.Set && len(left) == 1 && left[0].key == in.Mark {
			return bad("Оставь хотя бы одну отметку или выключи напоминания о дедлайнах.")
		}
		change = func(s *storage.Settings) { s.Marks = setOverride(s.Marks, in.Mark, in.Set, !extraMark[in.Mark]) }
	case in.ExamMark != 0:
		if !slices.Contains(examMarks, in.ExamMark) {
			return bad("Такой отметки нет.")
		}
		if !in.Set && !slices.ContainsFunc(examMarks, func(d int) bool { return d != in.ExamMark && b.examMarkOn(d) }) {
			return bad("Оставь хотя бы одну отметку или выключи напоминания о зачётах и экзаменах.")
		}
		change = func(s *storage.Settings) {
			s.ExamMarks = setOverride(s.ExamMarks, in.ExamMark, in.Set, !extraExamMark[in.ExamMark])
		}
	case in.Night != nil:
		change = func(s *storage.Settings) { s.NightSilent = !*in.Night }
	case in.ExamHour != nil:
		if !slices.Contains(examHours, *in.ExamHour) {
			return bad("Выбери время из списка.")
		}
		change = func(s *storage.Settings) { s.ExamHour = override(*in.ExamHour, examRemindHour) }
	case in.ScheduleDays != nil:
		if !slices.Contains(scheduleSpan, *in.ScheduleDays) {
			return bad("Выбери число дней из списка.")
		}
		change = func(s *storage.Settings) { s.ScheduleDays = override(*in.ScheduleDays, defScheduleDays) }
	case in.AI != nil:
		change = func(s *storage.Settings) { s.AIOff = !*in.AI }
	case in.Donate != nil:
		link, ok := boostyLink(*in.Donate)
		if !ok {
			return bad("Нужна ссылка на твою страницу Boosty, например boosty.to/имя.")
		}
		change = func(s *storage.Settings) { s.Donate = link }
	case in.Limit != "":
		top := maxUserLimit
		if in.Limit == "group" {
			top = maxGroupLimit
		}
		if in.Value < 1 || in.Value > top {
			return bad(fmt.Sprintf("Лимит может быть от 1 до %d.", top))
		}
		switch in.Limit {
		case "ask":
			change = func(s *storage.Settings) { s.AskLimit = override(in.Value, maxAskedPerDay) }
		case "parse":
			change = func(s *storage.Settings) { s.ParseLimit = override(in.Value, maxParsedPerDay) }
		case "editor":
			change = func(s *storage.Settings) { s.EditorLimit = override(in.Value, maxEditorPerDay) }
		case "group":
			change = func(s *storage.Settings) { s.AILimit = override(in.Value, b.cfg.AIDailyLimit) }
		default:
			return bad("Такого лимита нет.")
		}
	case in.Add != "":
		id, err := strconv.ParseInt(clean(in.Add), 10, 64)
		if err != nil || id <= 0 {
			return bad("Telegram ID — это число. Человек узнаёт его командой /myid у бота.")
		}
		if b.isEditorID(id) {
			return bad("У этого человека уже есть такие права.")
		}
		list := slices.Clone(b.editors())
		if len(list) >= maxEditors {
			return bad(fmt.Sprintf("Больше %d человек добавить нельзя.", maxEditors))
		}
		name, ok := b.memberName(id)
		if !ok {
			return bad("В чате группы нет человека с таким ID.")
		}
		list = withRole(append(list, storage.Editor{ID: id, Name: name}), id, in.Role)
		change = func(s *storage.Settings) { s.Editors = &list }
	case in.Who != 0:
		list := b.editors()
		switch {
		case in.Role == "":
			return bad("Выбери роль.")
		case !slices.ContainsFunc(list, func(e storage.Editor) bool { return e.ID == in.Who }):
			return bad("У этого человека уже нет прав. Открой настройки заново.")
		}
		list = withRole(list, in.Who, in.Role)
		change = func(s *storage.Settings) { s.Editors = &list }
	case in.Drop != 0:
		list := slices.DeleteFunc(slices.Clone(b.editors()), func(e storage.Editor) bool { return e.ID == in.Drop })
		change = func(s *storage.Settings) { s.Editors = &list }
	default:
		return bad("Не понял, что поменять.")
	}
	if err := b.saveSettings(change); err != nil {
		return nil, err
	}
	return b.apiSettings(ctx, r, u)
}
