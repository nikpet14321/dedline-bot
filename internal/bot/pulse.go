package bot

// Отметка на парах из «Пульса» МИРЭА. Во время пар бот смотрит две вещи: открыл ли преподаватель отметку группы
// (об этом пишет старосте) и не показали ли QR-код (об этом пишет всем, кто не выключил).
// Кто поставил отметку, Пульс студентам не говорит, поэтому QR бот угадывает: отметок «был» стало больше, а у старосты
// доступа к отметке нет. Сам бот никого не отмечает, имён из Пульса не хранит и никому не показывает.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/pulse"
	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

const (
	pulseQR   = "qr"   // на паре показали QR
	pulseOpen = "open" // старосте открыли отметку группы

	pulseEvery   = 45 * time.Second // во время пары
	pulseBetween = 10 * time.Minute // между парами и два часа после: доступ могут открыть и позже
	pulseIdle    = 30 * time.Minute
	pulseFrom    = 8 // раньше и позже пар не бывает
	pulseTo      = 23
	pulseAfter   = 2 * time.Hour
	pulseBefore  = 5 * time.Minute  // QR иногда показывают чуть раньше начала
	pulseLate    = 15 * time.Minute // впервые увидели пару позже, а отметки уже есть: QR, скорее всего, давно убрали
	pulseDays    = 7                // доступ открывают и к прошедшим парам: столько дней назад смотрим раз в полчаса

	pulseMax = 10 // столько пар перечисляем в одном сообщении
	maxReach = 500
	pulseKey = "Пульс"
)

var pulseKinds = []msgKind{
	{pulseQR, "QR на паре", "Когда на паре кто-то отметился"},
	{pulseOpen, "Доступ к отметке группы", "Когда преподаватель открыл его старосте"},
}

// pulseWatch — что бот помнит между проверками. После перезапуска узнаёт заново.
type pulseWatch struct {
	mu    sync.Mutex // проверка по расписанию и команда /pulse не идут одновременно
	seen  map[string]pulseSeen
	past  time.Time // когда смотрели прошедшие дни
	fails int
}

// pulseSeen — какой пара была в прошлую проверку.
type pulseSeen struct {
	present int  // сколько отмечено
	open    bool // мог отмечать староста
	start   time.Time
}

func (b *Bot) initPulse() error {
	if b.cfg.PulseURL == "" {
		return nil
	}
	c, err := pulse.New(b.cfg.PulseURL, b.cfg.SSOURL, b.sdo.Browser())
	if err != nil {
		return err
	}
	c.Around = func(login func() error) error {
		b.reloginMu.Lock() // в СДО и в Пульс входим по очереди: SSO может выдать новую cookie
		defer b.reloginMu.Unlock()
		if err := login(); err != nil {
			return err
		}
		id := b.sdo.SSO()
		return b.store.Update(func(s *storage.State) {
			if id != "" && !s.SSODead {
				s.SSOIdentity = id
			}
		})
	}
	b.pulse = c
	return nil
}

// pulseOn — Пульс настроен, и владелец не выключил его для всех.
func (b *Bot) pulseOn() bool { return b.pulse != nil && !b.prefs().PulseOff }

// ---------- кому писать ----------

// meet запоминает участника группы, который открыл личку с ботом: первым бот человеку написать не может.
func (b *Bot) meet(id int64) {
	if b.pulse == nil || b.api == nil {
		return
	}
	skip := false
	b.store.View(func(s *storage.State) { skip = s.Reach[id] || len(s.Reach) >= maxReach })
	if skip || !b.asked.first(id, b.now()) {
		return
	}
	if ok, err := b.isMember(id); err != nil || !ok {
		return
	}
	b.store.Update(func(s *storage.State) { s.Reach[id] = true })
}

// askedCache — кого недавно проверяли: посторонний не должен каждым сообщением вызывать запрос к Telegram.
type askedCache struct {
	mu sync.Mutex
	at map[int64]time.Time
}

func (c *askedCache) first(id int64, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at, ok := c.at[id]; ok && now.Sub(at) < 10*time.Minute {
		return false
	}
	if c.at == nil || len(c.at) >= 1000 {
		c.at = map[int64]time.Time{}
	}
	c.at[id] = now
	return true
}

// unmeet — человек остановил бота или вышел из группы. Его выбор «не присылать» остаётся.
func (b *Bot) unmeet(id int64) {
	b.store.Update(func(s *storage.State) { delete(s.Reach, id) })
}

func (b *Bot) pulseWants(id int64, kind string) (on bool) {
	b.store.View(func(s *storage.State) { on = !s.PulseMute[kind][id] })
	return on
}

func (b *Bot) setPulse(id int64, kind string, on bool) error {
	return b.store.Update(func(s *storage.State) {
		if on {
			delete(s.PulseMute[kind], id)
			return
		}
		if s.PulseMute[kind] == nil {
			s.PulseMute[kind] = map[int64]bool{}
		}
		s.PulseMute[kind][id] = true
	})
}

// pulseReach — кому придёт сообщение о QR.
func (b *Bot) pulseReach() []int64 {
	ids := map[int64]bool{}
	if b.cfg.AdminID != 0 {
		ids[b.cfg.AdminID] = true
	}
	for _, e := range b.editors() {
		ids[e.ID] = true
	}
	var list []int64
	b.store.View(func(s *storage.State) {
		for id := range s.Reach {
			ids[id] = true
		}
		for id := range ids {
			if !s.PulseMute[pulseQR][id] {
				list = append(list, id)
			}
		}
	})
	slices.Sort(list)
	return list
}

// pulseFor — какие из этих сообщений человек вообще может получать.
func (b *Bot) pulseFor(id int64) []msgKind {
	if !b.pulseOn() {
		return nil
	}
	if h, ok := b.head(); ok && h.ID == id || !ok && b.isAdminID(id) {
		return pulseKinds
	}
	return pulseKinds[:1]
}

// ---------- проверка ----------

func (b *Bot) pulseLoop(ctx context.Context) {
	for b.pulse != nil {
		select {
		case <-ctx.Done():
			return
		case <-time.After(b.jitter(b.checkPulse(ctx))):
		}
	}
}

// checkPulse проверяет пары дня и говорит, через сколько проверить снова.
func (b *Bot) checkPulse(ctx context.Context) time.Duration {
	now := b.now()
	if !b.pulseOn() || b.sdo.SSO() == "" || now.Hour() < pulseFrom || now.Hour() >= pulseTo {
		return pulseBetween
	}
	b.watch.mu.Lock()
	defer b.watch.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	lessons, err := b.pulse.Lessons(ctx, now)
	if err != nil {
		return b.pulseFailed(ctx, err)
	}
	recent := lessons
	if now.Sub(b.watch.past) >= pulseIdle {
		for i := 1; i <= pulseDays; i++ {
			list, err := b.pulse.Lessons(ctx, now.AddDate(0, 0, -i))
			if err != nil {
				return b.pulseFailed(ctx, err)
			}
			recent = append(recent[:len(recent):len(recent)], list...)
		}
		b.watch.past = now
	}
	b.pulseOpened(ctx, recent, now)
	wait := pulseIdle
	for _, l := range lessons {
		from := l.Start.Add(-pulseBefore)
		switch {
		case now.Before(from):
			wait = min(wait, max(from.Sub(now), pulseEvery))
			continue
		case now.After(l.End):
			if now.Before(l.End.Add(pulseAfter)) {
				wait = min(wait, pulseBetween)
			}
			continue
		}
		wait = pulseEvery
		if err := b.pulseLook(ctx, l, now); err != nil {
			return b.pulseFailed(ctx, err)
		}
	}
	b.watch.fails = 0
	var bad bool
	b.store.View(func(s *storage.State) { bad = s.LastErrors[pulseKey] != "" })
	if bad {
		b.clearErr(ctx, pulseKey, false)
	}
	return wait
}

// pulseFailed запоминает ошибку и проверяет всё реже, пока она не пройдёт.
func (b *Bot) pulseFailed(ctx context.Context, err error) time.Duration {
	b.watch.fails++
	if errors.Is(err, pulse.ErrLogin) {
		var dead bool
		b.store.View(func(s *storage.State) { dead = s.SSODead })
		if dead { // о сессии SSO владельцу уже написали
			return pulseIdle
		}
	}
	b.handleErr(ctx, pulseKey, err)
	if errors.Is(err, pulse.ErrBlocked) {
		return time.Hour
	}
	return min(time.Minute<<min(b.watch.fails, 10), pulseIdle)
}

// pulseOpened пишет старосте о парах, на которых ему открыли отметку группы. Закрыли и открыли снова — напишет ещё раз.
func (b *Bot) pulseOpened(ctx context.Context, lessons []pulse.Lesson, now time.Time) {
	var fresh []pulse.Lesson
	err := b.store.Update(func(s *storage.State) {
		for key, at := range s.PulseSent { // о давних парах больше не помним
			if at < now.AddDate(0, 0, -pulseDays-2).Unix() {
				delete(s.PulseSent, key)
			}
		}
		for _, l := range lessons {
			key := pulseOpen + "|" + l.ID
			if !l.CanMark(now) {
				delete(s.PulseSent, key)
			} else if s.PulseSent[key] == 0 {
				s.PulseSent[key] = l.Start.Unix()
				fresh = append(fresh, l)
			}
		}
	})
	if err != nil || len(fresh) == 0 { // не записали — не шлём, иначе напишем ещё раз
		return
	}
	who, note := b.cfg.AdminID, "\n\n<i>Пишу тебе, потому что староста не выбран: «Настройки бота» в приложении.</i>"
	if h, ok := b.head(); ok {
		who, note = h.ID, ""
	}
	if !b.pulseWants(who, pulseOpen) {
		return
	}
	slices.SortFunc(fresh, func(x, y pulse.Lesson) int { return x.Start.Compare(y.Start) })
	text, link := "🔓 <b>Открыли отметку группы</b>", b.pulse.URL("/")
	if len(fresh) == 1 {
		link = b.pulseLink(fresh[0])
	}
	for i, l := range fresh {
		if i == pulseMax {
			text += fmt.Sprintf("\n\nИ ещё пар: %d.", len(fresh)-i)
			break
		}
		text += "\n\n"
		if start := l.Start.In(b.cfg.Location); startOfDay(start) != startOfDay(now) {
			text += "<b>" + start.Format("02.01") + "</b> · "
		}
		text += b.pulsePair(l)
		if !l.OpenUntil.IsZero() {
			until, layout := l.OpenUntil.In(b.cfg.Location), "15:04"
			if startOfDay(until) != startOfDay(now) {
				layout = "02.01 15:04"
			}
			text += "\n   ⏳ Отметить можно до <b>" + until.Format(layout) + "</b>"
		}
	}
	b.sendKB(ctx, who, text+note, keyboard(row(tgbotapi.NewInlineKeyboardButtonURL("Отметить в «Пульсе»", link)),
		row(btn("🔕 Больше не присылать", "p:off:"+pulseOpen))))
}

// pulseLook смотрит, не показали ли на идущей паре QR. Похоже на то — пишет всем, один раз на пару.
func (b *Bot) pulseLook(ctx context.Context, l pulse.Lesson, now time.Time) error {
	key := pulseQR + "|" + l.ID
	var done bool
	b.store.View(func(s *storage.State) { done = s.PulseSent[key] != 0 })
	if done {
		return nil
	}
	info, err := b.pulse.Info(ctx, l.ID)
	if err != nil {
		return err
	}
	marks := []pulse.Mark{info.Mark}
	if info.SeesGroup() {
		list, err := b.pulse.Marks(ctx, l.ID, info.LogID)
		if err == nil {
			marks = list
		} else if !errors.Is(err, pulse.ErrDenied) {
			return err
		}
	}
	is := pulseSeen{start: l.Start, open: l.Open}
	for _, m := range marks {
		if m.Present {
			is.present++
		}
	}
	was, known := b.watch.seen[l.ID]
	if !known {
		// Доступ успели открыть и закрыть, или бот только что запустился: чьи это отметки, уже не понять.
		was.open = l.OpenUntil.After(l.Start.Add(-pulseBefore)) || now.After(l.Start.Add(pulseLate))
	}
	if b.watch.seen == nil {
		b.watch.seen = map[string]pulseSeen{}
	}
	for id, x := range b.watch.seen {
		if now.Sub(x.start) > 24*time.Hour {
			delete(b.watch.seen, id)
		}
	}
	b.watch.seen[l.ID] = is
	if is.open || was.open || is.present <= was.present {
		return nil
	}
	if err := b.store.Update(func(s *storage.State) { s.PulseSent[key] = l.Start.Unix() }); err != nil {
		return err // не записали — не шлём, иначе напишем ещё раз
	}
	b.pulseTell(ctx, l)
	return nil
}

func (b *Bot) pulseTell(ctx context.Context, l pulse.Lesson) {
	text := "📲 <b>Похоже, на паре показали QR</b>\n\n" + b.pulsePair(l) + "\n\nВ «Пульсе» появились отметки, и поставил их не староста."
	kb := keyboard(row(tgbotapi.NewInlineKeyboardButtonURL("Открыть «Пульс»", b.pulse.URL("/"))),
		row(btn("🔕 Больше не присылать", "p:off:"+pulseQR)))
	n := 0
	for _, id := range b.pulseReach() {
		if ok, err := b.isMember(id); err == nil && !ok && !b.isAdminID(id) {
			b.unmeet(id)
			continue
		}
		b.sendKB(ctx, id, text, kb) // мимо ленты событий: это личное
		n++
	}
	log.Printf("Пульс: похоже, на паре показали QR, написал людям: %d", n)
}

// pulsePair — «2 пара · 10:40 · 📖 Физика» с аудиторией и подгруппой.
func (b *Bot) pulsePair(l pulse.Lesson) string {
	text := pairLabel(schedule.Occurrence{Start: l.Start.In(b.cfg.Location), End: l.End.In(b.cfg.Location),
		Lesson: storage.Lesson{Category: l.Type, Summary: l.Subject}}) + placeTail(storage.Lesson{Location: strings.Join(l.Rooms, ", ")})
	if len(l.SubGroups) > 0 {
		var list []string
		for _, g := range l.SubGroups {
			list = append(list, fmt.Sprint(g))
		}
		text += "\n   👥 Подгруппа " + strings.Join(list, ", ")
	}
	return text
}

func (b *Bot) pulseLink(l pulse.Lesson) string {
	for _, r := range l.ID { // номер пришёл с сайта, в ссылку берём только похожий на номер
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return b.pulse.URL("/")
		}
	}
	return b.pulse.URL("/lessons/scheduled/" + l.ID)
}

// ---------- выключатели ----------

// pulseCallback — кнопки p:…: off:qr и on:qr под сообщением, t:qr — переключатель в /notify, all и now — владельцу в /pulse.
func (b *Bot) pulseCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) (screen, string) {
	id := cq.From.ID
	if !cq.Message.Chat.IsPrivate() {
		return screen{}, "Напиши мне в личку /notify"
	}
	action, kind, _ := strings.Cut(strings.TrimPrefix(cq.Data, "p:"), ":")
	switch action {
	case "all", "now":
		if !b.isAdminID(id) || b.pulse == nil {
			return screen{}, "Это кнопка только для владельца бота"
		}
		if action == "now" {
			go b.pulseReport(ctx)
			return screen{}, "🔄 Проверяю, отвечу сообщением"
		}
		b.settingsMu.Lock()
		defer b.settingsMu.Unlock()
		if err := b.saveSettings(func(s *storage.Settings) { s.PulseOff = !s.PulseOff }); err != nil {
			return screen{}, "Не получилось сохранить, попробуй ещё раз"
		}
		return b.pulseScreen(""), ""
	}
	i := slices.IndexFunc(pulseKinds, func(k msgKind) bool { return k.id == kind })
	if i < 0 {
		return screen{}, ""
	}
	on := action == "on" || action == "t" && !b.pulseWants(id, kind)
	problem := b.memberProblem(id)
	if problem != "" && action != "off" {
		return screen{}, problem
	}
	if problem == notMember { // вышел из группы: больше не пишем, а его выбор хранить незачем
		b.unmeet(id)
	} else if err := b.setPulse(id, kind, on); err != nil {
		return screen{}, "Не получилось сохранить, попробуй ещё раз"
	}
	switch action {
	case "t":
		return b.notifyScreen(id), ""
	case "on":
		return screen{"🔔 Включено: <b>" + pulseKinds[i].title + "</b>.", keyboard(row(btn("🔕 Выключить", "p:off:"+kind)))}, ""
	case "off":
		return screen{"🔕 Больше не присылаю: <b>" + pulseKinds[i].title + "</b>.\n\nВернуть можно кнопкой или в /notify.",
			keyboard(row(btn("🔔 Включить обратно", "p:on:"+kind)))}, ""
	}
	return screen{}, ""
}

// pulseRows — переключатели для экрана /notify.
func (b *Bot) pulseRows(id int64) (rows [][]tgbotapi.InlineKeyboardButton) {
	for _, k := range b.pulseFor(id) {
		rows = append(rows, row(btn(check(b.pulseWants(id, k.id), k.title), "p:t:"+k.id)))
	}
	return rows
}

// ---------- владельцу ----------

func (b *Bot) cmdPulse(ctx context.Context, m *tgbotapi.Message) {
	if !b.isAdmin(m) || !m.Chat.IsPrivate() {
		b.cmdNotify(m)
		return
	}
	switch {
	case b.pulse == nil:
		b.reply(m, "Пульс выключен в .env: PULSE_URL=off.")
	case b.sdo.SSO() == "":
		b.reply(m, "В Пульс я вхожу через SSO, а она не подключена.\n\n"+ssoHelp)
	default:
		b.reply(m, "🔄 Проверяю «Пульс», это до минуты.")
		go b.pulseReport(ctx)
	}
}

func (b *Bot) pulseReport(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	sc := b.pulseScreen(b.pulseCheckup(ctx))
	b.sendKB(ctx, b.cfg.AdminID, sc.text, sc.kb)
}

func (b *Bot) pulseScreen(checkup string) screen {
	text, all := "📡 <b>Пульс</b>\n\n", "⏸ Выключить для всех"
	if !b.pulseOn() {
		text += "Сообщения выключены для всех.\n"
		all = "▶️ Включить"
	}
	text += fmt.Sprintf("О QR узнают людей: %d. Это те, кто открывал личку со мной и не выключил сообщения.\n", len(b.pulseReach()))
	if h, ok := b.head(); ok {
		text += "О доступе к отметке пишу старосте"
		if h.Name != "" {
			text += " (" + esc(h.Name) + ")"
		}
		text += ".\n"
	} else {
		text += "Староста не выбран, поэтому о доступе к отметке пишу тебе.\n"
	}
	if checkup != "" {
		text += "\n" + checkup
	}
	return screen{text, keyboard(row(btn("🔄 Проверить", "p:now"), btn(all, "p:all")))}
}

// pulseCheckup смотрит, что Пульс показывает этому входу, и объясняет, чего ждать от уведомлений.
func (b *Bot) pulseCheckup(ctx context.Context) string {
	b.watch.mu.Lock()
	defer b.watch.mu.Unlock()
	fail := func(err error) string {
		text := "❌ " + esc(err.Error())
		if errors.Is(err, pulse.ErrLogin) {
			text += "\nПришли новую cookie: /sso"
		}
		return text
	}
	group, role, err := b.pulse.Me(ctx)
	if err != nil {
		return fail(err)
	}
	roleName := map[int]string{pulse.RoleStudent: "студент", pulse.RoleHead: "староста", pulse.RoleDeputy: "зам. старосты"}[role]
	if roleName == "" {
		roleName = "неизвестна"
	}
	text := "✅ Вход работает. Группа " + esc(orDash(group)) + ", роль: " + roleName + ".\n"

	// Берём последнюю начавшуюся пару за неделю: по ней видно, какие отметки доступны.
	now := b.now()
	var last pulse.Lesson
	open := 0
	for i := 0; i <= pulseDays; i++ {
		list, err := b.pulse.Lessons(ctx, now.AddDate(0, 0, -i))
		if err != nil {
			return text + fail(err)
		}
		if i == 0 {
			text += fmt.Sprintf("Пар сегодня: %d.\n", len(list))
		}
		for _, l := range list {
			if !l.Start.After(now) && l.Start.After(last.Start) {
				last = l
			}
			if l.CanMark(now) {
				open++
			}
		}
	}
	text += fmt.Sprintf("Открыто старосте сейчас: %d.\n", open)
	if last.ID == "" {
		return text + "За неделю пар не было, что видно в журнале, проверить не на чем."
	}
	info, err := b.pulse.Info(ctx, last.ID)
	if err != nil {
		return text + fail(err)
	}
	text += "Проверил по паре " + last.Start.In(b.cfg.Location).Format("02.01") + ": "
	const own = "видна только твоя отметка. О QR я узнаю, только когда отметишься ты."
	if !info.SeesGroup() {
		return text + own
	}
	marks, err := b.pulse.Marks(ctx, last.ID, info.LogID)
	if errors.Is(err, pulse.ErrDenied) {
		return text + own
	}
	if err != nil {
		return text + fail(err)
	}
	n := 0
	for _, m := range marks {
		if m.Present {
			n++
		}
	}
	return text + fmt.Sprintf("видны отметки группы, на ней были %d из %d.\n\n"+
		"Кто поставил отметку, Пульс не показывает. Если отметок стало больше, а у старосты доступа нет, я считаю, что показали QR. "+
		"Отметка, которую преподаватель поставил вручную, выглядит так же.", n, len(marks))
}
