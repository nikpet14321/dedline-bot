package bot

// Закрытые дедлайны: человек сдал работу раньше срока и отмечает это у себя. Дедлайн уходит из его списков, и бот больше
// не напоминает о нём в личку. У остальных и в чате группы ничего не меняется: сообщения там одни на всех.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const closePage = 8 // дедлайнов на одной странице выбора

var errDeadlineGone = apiErr{http.StatusNotFound, "Такого дедлайна уже нет: срок прошёл или его удалили."}

// deadlineFor ищет дедлайн по ID среди общих и личных этого человека. Вызывать под блокировкой состояния.
func deadlineFor(s *storage.State, id, who int64) *storage.Deadline {
	if id >= 0 {
		return s.Deadlines[strconv.FormatInt(id, 10)]
	}
	return findManual(s, int(-id), who)
}

// closedOf — ID дедлайнов, которые человек закрыл у себя. 0 (группа) — ничего не закрыто.
func (b *Bot) closedOf(who int64) (closed map[int64]int64) {
	if who == 0 {
		return nil
	}
	b.store.View(func(s *storage.State) { closed = maps.Clone(s.Closed[who]) })
	return closed
}

func isClosed(closed map[int64]int64, d *storage.Deadline) bool {
	_, ok := closed[d.ID]
	return ok
}

// withoutClosed убирает из списка то, что человек закрыл у себя.
func (b *Bot) withoutClosed(list []*storage.Deadline, who int64) []*storage.Deadline {
	closed := b.closedOf(who)
	return slices.DeleteFunc(list, func(d *storage.Deadline) bool { return isClosed(closed, d) })
}

// setClosed закрывает дедлайн у одного человека или открывает снова.
func (b *Bot) setClosed(who, id int64, on bool) (storage.Deadline, error) {
	var out storage.Deadline
	personal := false
	b.store.View(func(s *storage.State) {
		d := deadlineFor(s, id, who)
		personal = d != nil && d.Kind == personalKind
	})
	if !personal { // общие закрывают только участники группы: напоминания о них получают тоже только они
		switch b.memberProblem(who) {
		case notMember:
			return out, apiErr{http.StatusForbidden, notMember}
		case memberUnknown:
			return out, apiErr{http.StatusBadGateway, memberUnknown}
		}
	}
	found := false
	err := b.store.Update(func(s *storage.State) {
		d := deadlineFor(s, id, who)
		if d == nil || d.Time <= b.now().Unix() {
			return
		}
		found, out = true, *d
		if !on {
			delete(s.Closed[who], id)
			return
		}
		if s.Closed[who] == nil {
			s.Closed[who] = map[int64]int64{}
		}
		s.Closed[who][id] = d.Time
	})
	if err == nil && !found {
		err = errDeadlineGone
	}
	return out, err
}

// cleanClosed забывает закрытые дедлайны, которых больше нет. Пропавший раньше срока ещё помним: СДО может его вернуть.
// Срок обновляем: закрытый дедлайн остаётся закрытым и после переноса. Вызывать под блокировкой состояния.
func cleanClosed(s *storage.State, now time.Time) {
	for who, closed := range s.Closed {
		for id, at := range closed {
			if d := deadlineFor(s, id, who); d != nil {
				closed[id] = d.Time
			} else if at <= now.Unix() {
				delete(closed, id)
			}
		}
		if len(closed) == 0 {
			delete(s.Closed, who)
		}
	}
}

// ---------- личка ----------

// closeRow — кнопка под личным напоминанием: один дедлайн закрывается сразу, из нескольких надо выбрать.
func closeRow(items []reminderItem) []tgbotapi.InlineKeyboardButton {
	if len(items) == 1 {
		return row(btn("☑️ Закрыть, больше не напоминать", fmt.Sprintf("c:d:%d", items[0].d.ID)))
	}
	return row(btn("☑️ Закрыть сданное", "c:l:0"))
}

// closeScreen — выбор, что закрыть и что вернуть.
func (b *Bot) closeScreen(who int64, page int) screen {
	list := append(b.futureDeadlines(), b.personalDeadlines(who)...)
	if len(list) == 0 {
		return screen{noDeadlines, keyboard(row(btn("📋 Все дедлайны", "dl")))}
	}
	sortDeadlines(list)
	closed, loc := b.closedOf(who), b.cfg.Location
	pages := (len(list) + closePage - 1) / closePage
	page = min(max(page, 0), pages-1)
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, d := range list[page*closePage : min((page+1)*closePage, len(list))] {
		on, do := isClosed(closed, d), 1
		if on {
			do = 0
		}
		label := fmt.Sprintf("%s · %s — %s", time.Unix(d.Time, 0).In(loc).Format("02.01"), courseAbbr(d.Course), d.Name)
		rows = append(rows, row(btn(cut(check(on, label), 60), fmt.Sprintf("c:%d:%d:%d", do, d.ID, page))))
	}
	var nav []tgbotapi.InlineKeyboardButton
	if page > 0 {
		nav = append(nav, btn("◀️ Раньше", fmt.Sprintf("c:l:%d", page-1)))
	}
	if page < pages-1 {
		nav = append(nav, btn("Позже ▶️", fmt.Sprintf("c:l:%d", page+1)))
	}
	text := "☑️ <b>Что уже сдано?</b>\n\nНажми на дедлайн, чтобы закрыть его у себя: он уйдёт из твоего списка, и в личку я о нём больше не напомню. Второе нажатие вернёт его.\n\n<i>В чате группы ничего не меняется, напоминания там одни на всех.</i>"
	if pages > 1 {
		text += fmt.Sprintf("\n\nСтраница %d из %d", page+1, pages)
	}
	return screen{text, keyboard(append(rows, nav, row(btn("📋 Все дедлайны", "dl")))...)}
}

// closeCallback — кнопки c:…: l:<страница> — список, 1:<ID>:<страница> и 0:<ID>:<страница> — закрыть и вернуть из списка,
// d:<ID> и o:<ID> — то же под напоминанием.
func (b *Bot) closeCallback(cq *tgbotapi.CallbackQuery) (screen, string) {
	if !cq.Message.Chat.IsPrivate() {
		return screen{}, "Напиши мне в личку /deadlines"
	}
	who := cq.From.ID
	f := strings.Split(cq.Data, ":")
	if len(f) < 3 {
		return screen{}, ""
	}
	id, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return screen{}, ""
	}
	action, page := f[1], 0
	if len(f) > 3 {
		page, _ = strconv.Atoi(f[3])
	}
	if action == "l" {
		return b.closeScreen(who, int(id)), ""
	}
	if !slices.Contains([]string{"0", "1", "d", "o"}, action) {
		return screen{}, ""
	}
	on := action == "1" || action == "d"
	d, err := b.setClosed(who, id, on)
	if err != nil {
		var ae apiErr
		if !errors.As(err, &ae) {
			log.Printf("закрыть дедлайн: %v", err)
			return screen{}, "Не получилось сохранить, попробуй ещё раз"
		}
		return screen{}, ae.msg
	}
	if action == "0" || action == "1" {
		return b.closeScreen(who, page), map[bool]string{true: "☑️ Закрыто у тебя", false: "Снова в списке"}[on]
	}
	line := deadlineLine(&d, b.cfg.Location, b.now())
	list := row(btn("📋 Все дедлайны", "dl"))
	if !on {
		return screen{"↩️ <b>Дедлайн снова в твоём списке</b>\n\n" + line,
			keyboard(row(btn("☑️ Закрыть", fmt.Sprintf("c:d:%d", id))), list)}, ""
	}
	text := "☑️ <b>Дедлайн закрыт у тебя</b>\n\n" + line + "\n\nВ личку о нём больше не напомню."
	if d.Kind != personalKind {
		text += " В чате группы напоминания остаются, они одни на всех."
	}
	return screen{text, keyboard(row(btn("↩️ Вернуть", fmt.Sprintf("c:o:%d", id))), list)}, ""
}

// ---------- приложение ----------

func (b *Bot) apiCloseDeadline(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		Key    string `json:"key"` // как в deadlineDTO
		Closed bool   `json:"closed"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(in.Key, 10, 64)
	if err != nil {
		return nil, apiErr{http.StatusBadRequest, "Непонятный номер дедлайна."}
	}
	if _, err := b.setClosed(u.ID, id, in.Closed); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}
