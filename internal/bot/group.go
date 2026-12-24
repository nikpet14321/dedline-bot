package bot

// Всё, что касается чата группы: закреплённый список дедлайнов, тихие часы
// и изменения расписания на ближайшие дни.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

// now — текущее время (в тестах подменяется через b.clock).
func (b *Bot) now() time.Time {
	if b.clock != nil {
		return b.clock().In(b.cfg.Location)
	}
	return time.Now().In(b.cfg.Location)
}

// ---------- тихие часы ----------

func (b *Bot) quietAt(t time.Time) bool {
	from, to := b.quietHours()
	if from == to {
		return false
	}
	t = t.In(b.cfg.Location)
	m := t.Hour()*60 + t.Minute()
	if from < to {
		return m >= from && m < to
	}
	return m >= from || m < to // через полночь: 23:00–08:00
}

func (b *Bot) quietNow() bool { return b.quietAt(b.now()) }

// postGroup пишет в чат группы, а в тихие часы откладывает сообщение до утра.
func (b *Bot) postGroup(ctx context.Context, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if b.groupID() == 0 || !b.quietNow() {
		b.sendGroupKB(ctx, text, kb)
		return
	}
	q := storage.QueuedMsg{Text: text, At: b.now()}
	if kb != nil {
		q.KB, _ = json.Marshal(kb)
	}
	b.store.Update(func(s *storage.State) { s.Queued = append(s.Queued, q) })
	log.Printf("тихие часы: сообщение в группу отложено до утра")
}

// flushQueued отправляет отложенное за ночь, когда тихие часы закончились.
func (b *Bot) flushQueued(ctx context.Context) {
	if b.quietNow() {
		return
	}
	var queued []storage.QueuedMsg
	b.store.Update(func(s *storage.State) {
		queued, s.Queued = s.Queued, nil
	})
	for _, q := range queued {
		var kb *tgbotapi.InlineKeyboardMarkup
		if len(q.KB) > 0 {
			kb = &tgbotapi.InlineKeyboardMarkup{}
			if json.Unmarshal(q.KB, kb) != nil {
				kb = nil
			}
		}
		note := fmt.Sprintf("<i>🌙 Отложено с ночи, написано в %s</i>\n\n", q.At.In(b.cfg.Location).Format("15:04"))
		b.sendGroupKB(ctx, note+q.Text, kb)
	}
}

// ---------- закреплённый список дедлайнов ----------

const pinnedLimit = 3800 // запас до лимита Telegram в 4096 символов

func (b *Bot) futureDeadlines() []*storage.Deadline {
	now := b.now().Unix()
	var list []*storage.Deadline
	b.store.View(func(s *storage.State) {
		for _, d := range s.Deadlines {
			if d.Time > now {
				c := *d
				list = append(list, &c)
			}
		}
	})
	sortDeadlines(list)
	return list
}

// pinnedContent — текст и кнопки закреплённого сообщения. Очных работ в нём нет, только их число.
func (b *Bot) pinnedContent() (string, *tgbotapi.InlineKeyboardMarkup) {
	text := strings.Replace(b.deadlinesList(0, noRemind), "📋 <b>Дедлайны</b>", "📌 <b>Дедлайны</b> <i>· обновляется само</i>", 1)
	if utf8.RuneCountInString(text) > pinnedLimit {
		r := []rune(text)[:pinnedLimit]
		cut := string(r)
		if i := strings.LastIndex(cut, "\n"); i > 0 {
			cut = cut[:i]
		}
		text = cut + "\n\n… остальное — /deadlines"
	}
	list := b.futureDeadlines()
	all := len(list)
	list = slices.DeleteFunc(list, noRemind)
	if n := all - len(list); n > 0 {
		where := "/deadlines"
		if b.appLink() != "" {
			where = "смотри в приложении"
		}
		if len(list) == 0 {
			text = strings.Replace(text, noDeadlines, "📌 <b>Дедлайны</b>\n\nТаких, о которых нужно напоминать, сейчас нет.", 1)
		}
		text = strings.TrimRight(text, "\n") + fmt.Sprintf("\n\n🏫 Сдать лично: %d, %s", n, where)
	}
	var kb *tgbotapi.InlineKeyboardMarkup
	rows := deadlineButtons(list, b.cfg.Location, 5)
	if link := b.appLink(); link != "" {
		rows = append(rows, row(tgbotapi.NewInlineKeyboardButtonURL(appButtonText, link)))
	}
	if len(rows) > 0 {
		kb = keyboard(rows...)
	}
	return text, kb
}

func pinnedSig(text string, kb *tgbotapi.InlineKeyboardMarkup) string {
	if kb == nil {
		return text
	}
	j, _ := json.Marshal(kb)
	return text + string(j)
}

// updatePinned держит закреплённое сообщение в группе в актуальном виде.
// Правка сообщения никого не будит, поэтому тихие часы здесь не нужны.
func (b *Bot) updatePinned(ctx context.Context) {
	chat := b.groupID()
	if chat == 0 || b.api == nil {
		return
	}
	b.pinMu.Lock() // проверки, команды и приложение могут обновлять закреп одновременно
	defer b.pinMu.Unlock()
	text, kb := b.pinnedContent()
	sig := pinnedSig(text, kb)
	var id int
	var old string
	b.store.View(func(s *storage.State) {
		if s.PinnedChat == chat {
			id, old = s.PinnedID, s.PinnedSig
		}
	})
	if id != 0 && old == sig {
		return
	}
	if id != 0 {
		edit := tgbotapi.NewEditMessageText(chat, id, text)
		edit.ParseMode = tgbotapi.ModeHTML
		edit.DisableWebPagePreview = true
		edit.ReplyMarkup = kb
		_, err := b.api.Request(edit)
		if err == nil || strings.Contains(err.Error(), "message is not modified") {
			b.store.Update(func(s *storage.State) { s.PinnedSig = sig })
			return
		}
		if b.noticeMove(err) {
			chat, id = b.groupID(), 0
		} else if !pinnedGone(err) {
			log.Printf("закреп: не удалось обновить: %v", err) // сеть и т.п. — попробуем в следующий раз
			return
		}
		log.Printf("закреп: старое сообщение пропало (%v), создаю новое", err)
	}
	if err := b.createPinned(ctx, chat, text, kb, id); err != nil {
		log.Printf("закреп: %v", err)
	}
}

func pinnedGone(err error) bool {
	s := err.Error()
	return strings.Contains(s, "message to edit not found") || strings.Contains(s, "message can't be edited") ||
		strings.Contains(s, "MESSAGE_ID_INVALID")
}

// createPinned отправляет новый список дедлайнов в группу и закрепляет его без уведомления.
func (b *Bot) createPinned(ctx context.Context, chat int64, text string, kb *tgbotapi.InlineKeyboardMarkup, oldID int) error {
	msg := tgbotapi.NewMessage(chat, text)
	msg.ParseMode = tgbotapi.ModeHTML
	msg.DisableWebPagePreview = true
	msg.DisableNotification = true
	if kb != nil {
		msg.ReplyMarkup = *kb
	}
	sent, err := b.sendMessage(msg)
	if err != nil {
		return fmt.Errorf("не удалось отправить список: %w", err)
	}
	if now := b.groupID(); now != chat { // группа переехала прямо сейчас
		chat, oldID = now, 0
	}
	b.store.Update(func(s *storage.State) {
		s.PinnedChat, s.PinnedID, s.PinnedSig = chat, sent.MessageID, pinnedSig(text, kb)
	})
	if oldID != 0 {
		b.api.Request(tgbotapi.UnpinChatMessageConfig{ChatID: chat, MessageID: oldID}) // старое могли уже открепить — не важно
	}
	_, err = b.api.Request(tgbotapi.PinChatMessageConfig{ChatID: chat, MessageID: sent.MessageID, DisableNotification: true})
	var warn bool
	b.store.Update(func(s *storage.State) {
		warn = err != nil && !s.PinWarned
		s.PinWarned = err != nil
	})
	if err != nil {
		log.Printf("закреп: не удалось закрепить: %v", err)
	}
	if warn {
		b.sendAdmin(ctx, "📌 Я отправил в группу список дедлайнов, но не могу его закрепить. Сделай меня админом группы с правом «Закреплять сообщения» и напиши /pin.")
	}
	return nil
}

// cmdPin — заново отправить и закрепить список (например, если его открепили).
func (b *Bot) cmdPin(ctx context.Context, m *tgbotapi.Message) {
	if !b.isAdmin(m) {
		return
	}
	text, _ := b.repin(ctx)
	b.reply(m, text)
}

// repin заново отправляет и закрепляет список. Возвращает ответ пользователю и получилось ли.
func (b *Bot) repin(ctx context.Context) (string, bool) {
	chat := b.groupID()
	if chat == 0 {
		return "Сначала впиши GROUP_CHAT_ID в .env (узнать: /chatid в чате группы).", false
	}
	b.pinMu.Lock()
	defer b.pinMu.Unlock()
	var oldID int
	b.store.View(func(s *storage.State) {
		if s.PinnedChat == chat {
			oldID = s.PinnedID
		}
	})
	text, kb := b.pinnedContent()
	if err := b.createPinned(ctx, chat, text, kb, oldID); err != nil {
		return "❌ " + esc(err.Error()), false
	}
	var warned bool
	b.store.View(func(s *storage.State) { warned = s.PinWarned })
	if warned {
		return "📌 Список отправил, но закрепить не вышло — нужно право «Закреплять сообщения».", false
	}
	return "📌 Закрепил список дедлайнов в группе. Дальше буду обновлять его сам.", true
}

// ---------- изменения расписания на ближайшие дни ----------

// pairLabel — «2 пара · 10:40 · 📖 Матанализ».
func pairLabel(o schedule.Occurrence) string {
	t, title := splitType(o.Lesson)
	hm := o.Start.Format("15:04")
	s := hm
	if n, ok := pairStarts[hm]; ok {
		s = fmt.Sprintf("%d пара · %s", n, hm)
	}
	return s + " · " + t.emoji + " " + esc(title)
}

func placeTail(l storage.Lesson) string {
	var parts []string
	if l.Location != "" {
		parts = append(parts, "📍 "+esc(l.Location))
	}
	if l.Teacher != "" {
		parts = append(parts, "👤 "+esc(l.Teacher))
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n   " + strings.Join(parts, " · ")
}

// dayChanges сравнивает пары одного дня в старом и новом расписании.
// Пары, закончившиеся до after, не учитываются.
func dayChanges(old, cur map[string]storage.Lesson, day, after time.Time, loc *time.Location) []string {
	keep := func(os []schedule.Occurrence) []schedule.Occurrence {
		var out []schedule.Occurrence
		for _, o := range os {
			if o.End.After(after) {
				out = append(out, o)
			}
		}
		return out
	}
	was := keep(schedule.LessonsOn(old, day, loc))
	now := keep(schedule.LessonsOn(cur, day, loc))

	usedOld := make([]bool, len(was))
	usedNew := make([]bool, len(now))
	var out []string
	// Сначала та же пара в то же время (могла смениться аудитория или преподаватель), потом та же пара в другое время.
	for _, sameTime := range []bool{true, false} {
		for j, n := range now {
			if usedNew[j] {
				continue
			}
			for i, o := range was {
				if usedOld[i] || o.Lesson.Summary != n.Lesson.Summary || (sameTime && !o.Start.Equal(n.Start)) {
					continue
				}
				usedOld[i], usedNew[j] = true, true
				var ch []string
				if !o.Start.Equal(n.Start) || !o.End.Equal(n.End) {
					ch = append(ch, fmt.Sprintf("🕒 время: %s → <b>%s</b>", o.Start.Format("15:04"), n.Start.Format("15:04")))
				}
				if o.Lesson.Location != n.Lesson.Location {
					ch = append(ch, fmt.Sprintf("📍 аудитория: %s → <b>%s</b>", esc(orDash(o.Lesson.Location)), esc(orDash(n.Lesson.Location))))
				}
				if o.Lesson.Teacher != n.Lesson.Teacher {
					ch = append(ch, fmt.Sprintf("👤 преподаватель: %s → <b>%s</b>", esc(orDash(o.Lesson.Teacher)), esc(orDash(n.Lesson.Teacher))))
				}
				if len(ch) > 0 {
					out = append(out, "✏️ "+pairLabel(n)+"\n   "+strings.Join(ch, "\n   "))
				}
				break
			}
		}
	}
	for i, o := range was {
		if !usedOld[i] {
			out = append(out, "❌ <b>Отменена:</b> "+pairLabel(o))
		}
	}
	for j, n := range now {
		if !usedNew[j] {
			out = append(out, "➕ <b>Новая пара:</b> "+pairLabel(n)+placeTail(n.Lesson))
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// scheduleGroupNotice — сообщение в группу об изменениях на ближайшие дни (пустое, если их нет).
func (b *Bot) scheduleGroupNotice(old, cur map[string]storage.Lesson) (string, *tgbotapi.InlineKeyboardMarkup) {
	loc := b.cfg.Location
	now := b.now()
	today := startOfDay(now)
	var sb strings.Builder
	var buttons []tgbotapi.InlineKeyboardButton
	for i := range b.scheduleDays() {
		day := today.AddDate(0, 0, i)
		name, title := day.Format("02.01"), capitalize(dayTitle(day))
		if i < 2 {
			name = []string{"Сегодня", "Завтра"}[i]
			title = name + ", " + strings.ToLower(title)
		}
		ch := dayChanges(old, cur, day, now, loc)
		if len(ch) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "\n<b>%s:</b>\n%s\n", title, strings.Join(ch, "\n"))
		buttons = append(buttons, btn("🗓 "+name, "d:"+day.Format(dateKey)))
	}
	if sb.Len() == 0 {
		return "", nil
	}
	return "🔔 <b>Изменения в расписании</b>\n" + sb.String(), keyboard(slices.Collect(slices.Chunk(buttons, 3))...)
}
