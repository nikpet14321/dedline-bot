package bot

// Личные уведомления: напоминания об общих дедлайнах человеку в личку. Каждый сам включает их (/notify
// или приложение) и выбирает предметы и за сколько напомнить. На сообщения в группу это не влияет,
// а о личных дедлайнах бот и так напоминает хозяину по всем отметкам.

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

// markNames — отметки, которые человек может выбрать, для кнопок и приложения.
var markNames = func() map[string]string {
	names := map[string]string{}
	for _, m := range reminders {
		names[m.key] = m.name
	}
	return names
}()

const noSubject = "Без предмета" // так показываем noCourse: общие дедлайны, где предмет не указали

func newNotify() *storage.Notify {
	return &storage.Notify{Marks: map[string]bool{"1d": true, "3h": true}, Sent: map[string]int{}}
}

func copyNotify(n *storage.Notify) *storage.Notify {
	if n == nil {
		return newNotify()
	}
	c := *n
	c.Marks, c.Sent, c.Subjects = map[string]bool{}, map[string]int{}, slices.Clone(n.Subjects)
	for k, v := range n.Marks {
		c.Marks[k] = v
	}
	for k, v := range n.Sent {
		c.Sent[k] = v
	}
	return &c
}

func (b *Bot) notifyOf(id int64) (n *storage.Notify) {
	b.store.View(func(s *storage.State) { n = copyNotify(s.Notify[id]) })
	return n
}

// ---------- что пора отправить ----------

func wantsSubject(n *storage.Notify, course string) bool {
	if course == "" {
		course = noCourse
	}
	return !n.Some || slices.ContainsFunc(n.Subjects, func(s string) bool { return s == course || sameSubject(s, course) })
}

// markReached — самая срочная из наступивших отметок, считая с 1. 0 — ещё ни одна. marks — какие считать, nil — все.
func markReached(left time.Duration, marks map[string]bool) (n int) {
	for i, r := range reminders {
		if left <= r.d && (marks == nil || marks[r.key]) {
			n = i + 1
		}
	}
	return n
}

// notifySentKey меняется вместе со сроком: о перенесённом дедлайне напоминаем заново.
func notifySentKey(key string, d *storage.Deadline) string {
	return key + "|" + strconv.FormatInt(d.Time, 10)
}

// notifyDue — номер отметки, о которой человеку пора напомнить. 0 — не пора.
func notifyDue(n *storage.Notify, key string, d *storage.Deadline, now time.Time) int {
	left := time.Unix(d.Time, 0).Sub(now)
	if !n.On || left <= 0 || noRemind(d) || !wantsSubject(n, d.Course) {
		return 0
	}
	if m := markReached(left, n.Marks); m > n.Sent[notifySentKey(key, d)] {
		return m
	}
	return 0
}

// changeNotify меняет настройки человека. Отметки, которые при новых настройках уже позади, считаем отправленными:
// иначе после включения пришло бы сразу всё. То, что бот ещё не успел отправить, остаётся в очереди.
func (b *Bot) changeNotify(id int64, fn func(n *storage.Notify)) error {
	now := b.now()
	return b.store.Update(func(s *storage.State) {
		old, cur := copyNotify(s.Notify[id]), copyNotify(s.Notify[id])
		fn(cur)
		for key, d := range s.Deadlines {
			if notifyDue(old, key, d, now) == 0 && notifyDue(cur, key, d, now) > 0 {
				cur.Sent[notifySentKey(key, d)] = markReached(time.Unix(d.Time, 0).Sub(now), cur.Marks)
			}
		}
		s.Notify[id] = cur
	})
}

// takeNotify собирает напоминания одному человеку и отмечает их отправленными. Вызывать под блокировкой состояния.
// В тихие часы, как и в группе, уходят только срочные, остальные ждут утра.
// closed — что человек закрыл у себя, об этом молчим.
func takeNotify(n *storage.Notify, ds map[string]*storage.Deadline, closed map[int64]int64, now time.Time, quiet bool) []reminderItem {
	var items []reminderItem
	live := map[string]int{}
	for key, d := range ds {
		sent := notifySentKey(key, d)
		if v := n.Sent[sent]; v > 0 && d.Time > now.Unix() {
			live[sent] = v
		}
		if left := time.Unix(d.Time, 0).Sub(now); left > 0 && (noRemind(d) || isClosed(closed, d)) { // если метку поменяют или дедлайн вернут, старое не придёт
			live[sent] = max(live[sent], markReached(left, n.Marks))
			continue
		}
		m := notifyDue(n, key, d, now)
		if m == 0 || quiet && !urgentReminder[reminders[m-1].key] {
			continue
		}
		live[sent] = m
		// Новое задание могло появиться уже после отметки, поэтому в заголовке — сколько осталось на самом деле.
		i := markReached(time.Unix(d.Time, 0).Sub(now), nil) - 1
		items = append(items, reminderItem{*d, reminders[i].title, i})
	}
	n.Sent = live // о прошедших и перенесённых больше не помним
	sortReminders(items)
	return items
}

// sendNotify отправляет личные уведомления всем, кому пора.
func (b *Bot) sendNotify(ctx context.Context, now time.Time) {
	due := map[int64][]reminderItem{}
	b.store.View(func(s *storage.State) {
		for id, n := range s.Notify {
			if n.On {
				due[id] = nil
			}
		}
	})
	if len(due) == 0 {
		return
	}
	b.store.Update(func(s *storage.State) {
		for id := range due {
			if n := s.Notify[id]; n != nil {
				due[id] = takeNotify(n, s.Deadlines, s.Closed[id], now, b.quietAt(now))
			}
		}
	})
	for id, items := range due {
		if len(items) == 0 {
			continue
		}
		if ok, err := b.isMember(id); err == nil && !ok { // вышел из группы
			log.Printf("личные уведомления: человек вышел из группы, выключаю")
			b.changeNotify(id, func(n *storage.Notify) { n.On = false })
			continue
		}
		text, kb := reminderMessage("Напоминание о дедлайнах", items, b.cfg.Location, now)
		kb.InlineKeyboard = append(kb.InlineKeyboard, closeRow(items), row(btn("⚙️ Настроить", "n:home")))
		b.sendKB(ctx, id, text, kb) // мимо ленты событий: её видят все
	}
}

// ---------- выбор ----------

// notifySubjects — предметы, из которых можно выбирать: из расписания, из дедлайнов и уже выбранные.
func (b *Bot) notifySubjects(n *storage.Notify) []string {
	list := b.fileSubjects()
	add := func(name string) {
		if name != "" && name != noCourse && !slices.ContainsFunc(list, func(s string) bool { return s == name || sameSubject(s, name) }) {
			list = append(list, name)
		}
	}
	for _, d := range b.futureDeadlines() {
		add(d.Course)
	}
	for _, s := range n.Subjects {
		add(s)
	}
	slices.Sort(list)
	return append(slices.DeleteFunc(list, func(s string) bool { return s == noCourse }), noCourse)
}

func subjectLabel(s string) string {
	if s == noCourse {
		return noSubject
	}
	return s
}

func pickSubject(n *storage.Notify, name string, on bool) {
	n.Subjects = slices.DeleteFunc(n.Subjects, func(s string) bool { return s == name || sameSubject(s, name) })
	if on {
		n.Subjects = append(n.Subjects, name)
	}
}

func hasMarks(marks map[string]bool) bool {
	for _, on := range marks {
		if on {
			return true
		}
	}
	return false
}

const lastMark = "Оставь хотя бы одну отметку или выключи уведомления."

// ---------- личка ----------

func (b *Bot) cmdNotify(m *tgbotapi.Message) {
	if m.From == nil {
		return
	}
	if !m.Chat.IsPrivate() {
		b.reply(m, "Напиши мне в личку /notify: там каждый настраивает напоминания для себя.")
		return
	}
	if problem := b.memberProblem(m.From.ID); problem != "" {
		b.reply(m, problem)
		return
	}
	b.replyScreen(m, b.notifyScreen(m.From.ID))
}

func check(on bool, text string) string {
	if on {
		return "✅ " + text
	}
	return "▫️ " + text
}

func (b *Bot) notifyScreen(id int64) screen {
	n := b.notifyOf(id)
	text := "🔔 <b>Личные уведомления</b>\n\nНапомню тебе в личку о дедлайнах группы. Предметы и время выбираешь сам, в группе ничего не меняется. О сроках работ, которые сдают лично 🏫, не напоминаю. О закрытых у тебя тоже."
	extra := b.pulseRows(id)
	if len(extra) > 0 {
		text += "\n\n📲 Ещё пишу, когда на паре показывают QR для отметки. Это выключается отдельно."
	}
	if !n.On {
		rows := append([][]tgbotapi.InlineKeyboardButton{row(btn("🔔 Напоминать о дедлайнах", "n:on"))}, extra...)
		return screen{text + "\n\nСейчас напоминания о дедлайнах выключены.", keyboard(append(rows, row(btn("☰ Меню", "menu")))...)}
	}
	var marks []string
	var bs []tgbotapi.InlineKeyboardButton
	for _, r := range reminders {
		if n.Marks[r.key] {
			marks = append(marks, markNames[r.key])
		}
		bs = append(bs, btn(check(n.Marks[r.key], markNames[r.key]), "n:m:"+r.key))
	}
	subjects := "все"
	if n.Some {
		subjects = "ни одного, напоминаний не будет"
		if len(n.Subjects) > 0 {
			names := []string{}
			for _, s := range n.Subjects {
				names = append(names, subjectLabel(s))
			}
			subjects = strings.Join(names, ", ")
		}
	}
	text += "\n\nЗа сколько: <b>" + strings.Join(marks, ", ") + "</b>\nПредметы: <b>" + esc(cut(subjects, 600)) + "</b>"
	if q := b.quietText(); q != "" {
		text += "\n\n<i>Ночью (" + q + ") пишу только за 3 часа и за час, остальное придёт утром.</i>"
	}
	rows := append([][]tgbotapi.InlineKeyboardButton{bs[:3], bs[3:], row(btn("📚 Выбрать предметы", "n:s"))}, extra...)
	return screen{text, keyboard(append(rows, row(btn("🔕 Не напоминать", "n:off"), btn("☰ Меню", "menu")))...)}
}

func (b *Bot) notifySubjectsScreen(id int64) screen {
	n := b.notifyOf(id)
	rows := [][]tgbotapi.InlineKeyboardButton{row(btn(check(!n.Some, "Все предметы"), "n:a"))}
	for _, s := range b.notifySubjects(n) {
		rows = append(rows, row(btn(check(n.Some && wantsSubject(n, s), cut(subjectLabel(s), 50)), "n:x:"+subjectHash(s))))
	}
	return screen{"📚 <b>О каких предметах напоминать</b>\n\nНажми на предмет, чтобы добавить его или убрать.",
		keyboard(append(rows, row(btn("◀️ Назад", "n:home")))...)}
}

// notifyCallback — кнопки n:…: home — экран, on и off, m:3d — отметка, s — предметы, a — все предметы, x:<хеш> — один предмет.
func (b *Bot) notifyCallback(cq *tgbotapi.CallbackQuery) (screen, string) {
	id := cq.From.ID
	if !cq.Message.Chat.IsPrivate() {
		return screen{}, "Напиши мне в личку /notify"
	}
	action, arg, _ := strings.Cut(strings.TrimPrefix(cq.Data, "n:"), ":")
	if problem := b.memberProblem(id); problem != "" && action != "off" {
		return screen{}, problem
	}
	var change func(n *storage.Notify)
	next, answer := b.notifyScreen, ""
	switch action {
	case "home":
	case "s":
		next = b.notifySubjectsScreen
	case "on", "off":
		change = func(n *storage.Notify) { n.On = action == "on" }
	case "m":
		if markNames[arg] == "" {
			return screen{}, ""
		}
		change = func(n *storage.Notify) {
			if n.Marks[arg] = !n.Marks[arg]; !hasMarks(n.Marks) {
				n.Marks[arg], answer = true, lastMark
			}
		}
	case "a":
		next = b.notifySubjectsScreen
		change = func(n *storage.Notify) { n.Some = !n.Some }
	case "x":
		next = b.notifySubjectsScreen
		list := b.notifySubjects(b.notifyOf(id))
		i := slices.IndexFunc(list, func(s string) bool { return subjectHash(s) == arg })
		if i < 0 {
			return screen{}, "Такого предмета уже нет, открой список заново"
		}
		change = func(n *storage.Notify) {
			pickSubject(n, list[i], !n.Some || !wantsSubject(n, list[i])) // после «Все предметы» первое нажатие выбирает
			n.Some = true
		}
	default:
		return screen{}, ""
	}
	if change != nil {
		if err := b.changeNotify(id, change); err != nil {
			log.Printf("личные уведомления: %v", err)
			return screen{}, "Не получилось сохранить, попробуй ещё раз"
		}
	}
	if answer != "" {
		return screen{}, answer
	}
	return next(id), ""
}

// ---------- приложение ----------

func (b *Bot) apiNotify(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	n := b.notifyOf(u.ID)
	marks, subjects := []map[string]any{}, []map[string]any{}
	for _, r := range reminders {
		marks = append(marks, map[string]any{"key": r.key, "title": markNames[r.key], "on": n.Marks[r.key]})
	}
	for _, s := range b.notifySubjects(n) {
		subjects = append(subjects, map[string]any{"name": s, "title": subjectLabel(s), "on": n.Some && wantsSubject(n, s)})
	}
	pairs := []map[string]any{}
	for _, k := range b.pulseFor(u.ID) {
		pairs = append(pairs, map[string]any{"id": k.id, "title": k.title, "text": k.text, "on": b.pulseWants(u.ID, k.id)})
	}
	return map[string]any{"on": n.On, "all": !n.Some, "marks": marks, "subjects": subjects, "pulse": pairs}, nil
}

// apiSaveNotify меняет что-то одно и возвращает все настройки заново.
func (b *Bot) apiSaveNotify(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		On      *bool  `json:"on"`
		All     *bool  `json:"all"`
		Mark    string `json:"mark"`
		Subject string `json:"subject"`
		Pulse   string `json:"pulse"` // qr или open, см. pulseKinds
		Set     bool   `json:"set"`   // включить mark, subject или pulse
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	var problem string
	var change func(n *storage.Notify)
	switch {
	case in.On != nil:
		change = func(n *storage.Notify) { n.On = *in.On }
	case in.All != nil:
		change = func(n *storage.Notify) { n.Some = !*in.All }
	case markNames[in.Mark] != "":
		change = func(n *storage.Notify) {
			was := n.Marks[in.Mark]
			if n.Marks[in.Mark] = in.Set; !hasMarks(n.Marks) {
				n.Marks[in.Mark], problem = was, lastMark
			}
		}
	case slices.Contains(b.notifySubjects(b.notifyOf(u.ID)), in.Subject):
		change = func(n *storage.Notify) { n.Some = true; pickSubject(n, in.Subject, in.Set) }
	case slices.ContainsFunc(b.pulseFor(u.ID), func(k msgKind) bool { return k.id == in.Pulse }):
	default:
		return nil, apiErr{http.StatusBadRequest, "Не понял, что поменять."}
	}
	var err error
	if change != nil {
		err = b.changeNotify(u.ID, change)
	} else {
		err = b.setPulse(u.ID, in.Pulse, in.Set)
	}
	if err != nil {
		return nil, err
	}
	if problem != "" {
		return nil, apiErr{http.StatusBadRequest, problem}
	}
	out, err := b.apiNotify(ctx, r, u)
	if err == nil && (in.On != nil && *in.On || change == nil && in.Set) {
		out.(map[string]any)["noDM"] = !b.canWriteTo(u.ID)
	}
	return out, err
}
