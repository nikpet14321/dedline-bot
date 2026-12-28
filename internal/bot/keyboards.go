package bot

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

// Данные кнопок (callback_data, не длиннее 64 байт):
//
//	d:20261214  — расписание на день
//	w:20261214  — расписание на неделю, начиная с понедельника
//	dl          — дедлайны
//	menu        — главное меню
//	st          — статус (только владелец)
//	rm:12       — удалить свой дедлайн №12
//	sh:12       — сделать личный дедлайн №12 общим
//	t:…         — поддержка и предложка (см. support.go)
//	f:…         — файлы с домашкой, см. files.go
//	c:…         — закрыть дедлайн у себя, см. close.go
//	n:…         — личные уведомления, см. notify.go
//	p:…         — отметка на парах, см. pulse.go
//	r:…         — как сдавать: лично или из дома, см. rules.go и survey.go
//	chk         — проверить сейчас (только владелец)
const dateKey = "20060102"

type screen struct {
	text string
	kb   *tgbotapi.InlineKeyboardMarkup
}

func btn(text, data string) tgbotapi.InlineKeyboardButton {
	return tgbotapi.NewInlineKeyboardButtonData(text, data)
}

func row(bs ...tgbotapi.InlineKeyboardButton) []tgbotapi.InlineKeyboardButton { return bs }

func keyboard(rows ...[]tgbotapi.InlineKeyboardButton) *tgbotapi.InlineKeyboardMarkup {
	var nonEmpty [][]tgbotapi.InlineKeyboardButton
	for _, r := range rows {
		if len(r) > 0 {
			nonEmpty = append(nonEmpty, r)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	kb := tgbotapi.NewInlineKeyboardMarkup(nonEmpty...)
	return &kb
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func mondayOf(t time.Time) time.Time {
	d := startOfDay(t)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// ---------- сокращения для подписей кнопок ----------

var shortWords = map[string]bool{"и": true, "в": true, "во": true, "для": true, "с": true, "на": true, "по": true, "к": true, "о": true}

// courseAbbr: «Алгоритмы и структуры данных» → «АиСД»; короткие названия не трогаем.
func courseAbbr(name string) string {
	if len([]rune(name)) <= 16 {
		return name
	}
	var sb strings.Builder
	for _, w := range strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || r == '-' || r == ',' }) {
		r := []rune(w)
		if shortWords[strings.ToLower(w)] {
			sb.WriteString(strings.ToLower(string(r[:1])))
		} else {
			sb.WriteString(strings.ToUpper(string(r[:1])))
		}
	}
	return sb.String()
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// deadlineButtons — кнопки-ссылки на задания (не больше max).
func deadlineButtons(ds []*storage.Deadline, loc *time.Location, max int) [][]tgbotapi.InlineKeyboardButton {
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, d := range ds {
		if len(rows) >= max {
			break
		}
		if !strings.HasPrefix(d.URL, "http") {
			continue
		}
		icon := "📝"
		if d.Kind == "close" {
			icon = "🧪"
		}
		label := fmt.Sprintf("%s %s · %s — %s", icon, time.Unix(d.Time, 0).In(loc).Format("02.01"), courseAbbr(d.Course), d.Name)
		rows = append(rows, row(tgbotapi.NewInlineKeyboardButtonURL(cut(label, 60), d.URL)))
	}
	return rows
}

// ---------- клавиатуры ----------

func dayKeyboard(day, now time.Time) *tgbotapi.InlineKeyboardMarkup {
	prev, next := day.AddDate(0, 0, -1), day.AddDate(0, 0, 1)
	today := "Сегодня"
	if startOfDay(day).Equal(startOfDay(now)) {
		today = "· Сегодня ·"
	}
	return keyboard(
		row(
			btn("◀️ "+weekdayShort[prev.Weekday()]+" "+prev.Format("02.01"), "d:"+prev.Format(dateKey)),
			btn(today, "d:"+now.Format(dateKey)),
			btn(weekdayShort[next.Weekday()]+" "+next.Format("02.01")+" ▶️", "d:"+next.Format(dateKey)),
		),
		row(
			btn("📅 Неделя", "w:"+mondayOf(day).Format(dateKey)),
			btn("📋 Дедлайны", "dl"),
		),
	)
}

func weekRange(monday time.Time) string {
	sunday := monday.AddDate(0, 0, 6)
	if monday.Month() == sunday.Month() {
		return fmt.Sprintf("%02d–%s", monday.Day(), sunday.Format("02.01"))
	}
	return monday.Format("02.01") + "–" + sunday.Format("02.01")
}

func weekKeyboard(monday, now time.Time) *tgbotapi.InlineKeyboardMarkup {
	prev, next := monday.AddDate(0, 0, -7), monday.AddDate(0, 0, 7)
	this := "Эта неделя"
	if monday.Equal(mondayOf(now)) {
		this = "· Эта неделя ·"
	}
	var days []tgbotapi.InlineKeyboardButton
	for i := 0; i < 6; i++ { // пн–сб
		d := monday.AddDate(0, 0, i)
		label := capitalize(weekdayShort[d.Weekday()])
		if startOfDay(d).Equal(startOfDay(now)) {
			label = "•" + label + "•"
		}
		days = append(days, btn(label, "d:"+d.Format(dateKey)))
	}
	return keyboard(
		row(
			btn("◀️ "+weekRange(prev), "w:"+prev.Format(dateKey)),
			btn(this, "w:"+mondayOf(now).Format(dateKey)),
			btn(weekRange(next)+" ▶️", "w:"+next.Format(dateKey)),
		),
		days,
		row(btn("📋 Дедлайны", "dl")),
	)
}

func menuKeyboard(admin, private bool) *tgbotapi.InlineKeyboardMarkup {
	rows := [][]tgbotapi.InlineKeyboardButton{
		row(btn("📋 Дедлайны", "dl"), btn("🗓 Сегодня", "d:today")),
		row(btn("🗓 Завтра", "d:tomorrow"), btn("📅 Неделя", "w:this")),
		row(btn("🎓 Зачёты и экзамены", "ex")),
	}
	if private {
		rows = append(rows, row(btn("🔔 Напоминать мне в личку", "n:home")), row(btn("🛟 Поддержка", "t:q"), btn("💡 Предложить идею", "t:i")))
	}
	if admin {
		rows = append(rows, row(btn("📊 Статус", "st"), btn("🔄 Проверить", "chk")), row(btn("📥 Обращения", "t:l")))
	}
	return keyboard(rows...)
}

// ---------- экраны ----------

func (b *Bot) dayScreen(day time.Time) screen {
	now := time.Now().In(b.cfg.Location)
	return screen{b.lessonsText(day), dayKeyboard(day, now)}
}

// weekScreen — неделя с парами и дедлайнами. who — чьи личные дедлайны добавить (см. viewer).
func (b *Bot) weekScreen(monday time.Time, who int64) screen {
	lessons, weeks := b.scheduleData()
	now := time.Now().In(b.cfg.Location)
	kb := weekKeyboard(monday, now)
	if len(lessons) == 0 {
		return screen{noSchedule, kb}
	}
	return screen{weekView(lessons, weeks, monday, now, b.cfg.Location, b.withoutClosed(append(b.futureDeadlines(), b.personalDeadlines(who)...), who)), kb}
}

// currentWeekMonday — понедельник «текущей» недели; в воскресенье это уже следующая.
func (b *Bot) currentWeekMonday(shift int) time.Time {
	now := time.Now().In(b.cfg.Location)
	if now.Weekday() == time.Sunday {
		shift++
	}
	return mondayOf(now).AddDate(0, 0, 7*shift)
}

func (b *Bot) deadlinesScreen(who int64) screen {
	loc := b.cfg.Location
	now := time.Now().In(loc)
	var upcoming []*storage.Deadline
	b.store.View(func(s *storage.State) {
		for _, d := range s.Deadlines {
			if d.Time > now.Unix() {
				c := *d
				upcoming = append(upcoming, &c)
			}
		}
	})
	upcoming = append(upcoming, b.personalDeadlines(who)...)
	sortDeadlines(upcoming)
	rows := deadlineButtons(b.withoutClosed(slices.Clone(upcoming), who), loc, 5)
	if who != 0 && len(upcoming) > 0 {
		rows = append(rows, row(btn("☑️ Закрыть сданное", "c:l:0")))
	}
	rows = append(rows, row(btn("🔄 Обновить", "dl"), btn("🗓 Сегодня", "d:today")))
	return screen{fit(b.deadlinesText(who)), keyboard(rows...)}
}

func (b *Bot) menuScreen(userID int64, private bool) screen {
	admin := b.isAdminID(userID) && private
	return screen{b.helpText(admin), menuKeyboard(admin, private)}
}

func (b *Bot) statusScreen() screen {
	return screen{b.statusText(), keyboard(
		row(btn("🔄 Проверить сейчас", "chk"), btn("🔃 Обновить", "st")),
		row(tgbotapi.NewInlineKeyboardButtonURL("🔑 Открыть СДО", b.cfg.SDOURL)),
	)}
}

// fit обрезает текст под лимит сообщения Telegram (для редактирования сообщения на месте).
func fit(text string) string {
	parts := splitMessage(text, 3900)
	if len(parts) == 1 {
		return text
	}
	return parts[0] + "\n…"
}

// ---------- нажатия ----------

func (b *Bot) handleCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) {
	answer := ""
	defer func() {
		if _, err := b.api.Request(tgbotapi.NewCallback(cq.ID, answer)); err != nil {
			log.Printf("ответ на нажатие: %v", err)
		}
	}()
	if cq.Message == nil {
		return
	}
	private := cq.Message.Chat.IsPrivate()
	if private {
		b.meet(cq.From.ID)
	}
	loc := b.cfg.Location
	now := time.Now().In(loc)

	var sc screen
	data := cq.Data
	switch {
	case data == "d:today":
		sc = b.dayScreen(now)
	case data == "d:tomorrow":
		sc = b.dayScreen(now.AddDate(0, 0, 1))
	case data == "w:this":
		sc = b.weekScreen(b.currentWeekMonday(0), viewer(cq.Message.Chat, cq.From))
	case strings.HasPrefix(data, "d:"):
		day, err := time.ParseInLocation(dateKey, strings.TrimPrefix(data, "d:"), loc)
		if err != nil {
			return
		}
		sc = b.dayScreen(day)
	case strings.HasPrefix(data, "w:"):
		day, err := time.ParseInLocation(dateKey, strings.TrimPrefix(data, "w:"), loc)
		if err != nil {
			return
		}
		sc = b.weekScreen(mondayOf(day), viewer(cq.Message.Chat, cq.From))
	case data == "dl":
		sc = b.deadlinesScreen(viewer(cq.Message.Chat, cq.From))
	case data == "ex":
		sc = b.examsScreen()
	case strings.HasPrefix(data, "rm:"):
		n, err := strconv.Atoi(strings.TrimPrefix(data, "rm:"))
		if err != nil {
			return
		}
		line, err := b.removeManual(ctx, n, cq.From, viewer(cq.Message.Chat, cq.From), cq.Message.Chat.ID != b.groupID())
		if err != nil {
			answer = cut(err.Error(), 190)
			return
		}
		answer = "🗑 Удалено"
		sc = screen{"🗑 <b>Дедлайн удалён</b>\n\n" + line, keyboard(row(btn("📋 Все дедлайны", "dl")))}
	case strings.HasPrefix(data, "sh:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(data, "sh:"))
		d, err := b.shareManual(ctx, n, cq.From, viewer(cq.Message.Chat, cq.From))
		if err != nil {
			answer = cut(capitalize(err.Error()), 190)
			return
		}
		answer = "👥 Теперь его видит вся группа"
		sc = screen{fmt.Sprintf("👥 <b>Общий дедлайн №%d</b>\n\n%s\n\n%s", n, deadlineLine(&d, loc, b.now()), sharedNote(&d)),
			keyboard(row(btn("🗑 Удалить", fmt.Sprintf("rm:%d", n)), btn("📋 Все дедлайны", "dl")))}
	case strings.HasPrefix(data, "f:"):
		if sc, answer = b.fileCallback(ctx, cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "v:"):
		answer = cut(b.voteCallback(cq), 190)
		return
	case strings.HasPrefix(data, "n:"):
		if sc, answer = b.notifyCallback(cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "c:"):
		if sc, answer = b.closeCallback(cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "p:"):
		if sc, answer = b.pulseCallback(ctx, cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "r:"):
		if sc, answer = b.rulesCallback(ctx, cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "g:"):
		if sc, answer = b.guessCallback(ctx, cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case strings.HasPrefix(data, "t:"):
		if sc, answer = b.ticketCallback(ctx, cq); sc.text == "" {
			answer = cut(answer, 190)
			return
		}
	case data == "menu":
		sc = b.menuScreen(cq.From.ID, private)
	case data == "st" || data == "chk":
		if !b.isAdminID(cq.From.ID) {
			answer = "Это кнопка только для владельца бота"
			return
		}
		if data == "chk" {
			b.triggerCheck()
			answer = "🔄 Проверка запущена"
			return
		}
		sc = b.statusScreen()
	default:
		return
	}

	if data == "menu" && b.appEnabled() {
		answer = b.editWithApp(cq.Message, sc)
		return
	}
	edit := tgbotapi.NewEditMessageText(cq.Message.Chat.ID, cq.Message.MessageID, sc.text)
	edit.ParseMode = tgbotapi.ModeHTML
	edit.DisableWebPagePreview = true
	edit.ReplyMarkup = sc.kb
	if _, err := b.api.Request(edit); err != nil {
		if strings.Contains(err.Error(), "message is not modified") {
			answer = "Уже актуально 👌"
			return
		}
		log.Printf("редактирование сообщения: %v", err)
		answer = "Не получилось обновить, попробуй ещё раз"
	}
}
