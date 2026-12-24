package bot

// Голосование группы за идеи. Владелец публикует удачную идею из предложки своими словами и без имени автора,
// участники ставят «+1» кнопкой в группе или в приложении.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const (
	maxPollText = 600
	pollDelay   = 3 * time.Second // счётчик в группе правим не на каждый голос: Telegram ограничивает частоту
)

var errNoPoll = apiErr{http.StatusNotFound, "Голосование за эту идею уже закончилось."}

// pollOpen — за идею ещё можно голосовать.
func pollOpen(t *storage.Ticket) bool {
	return t.Poll != nil && !t.Archived && !t.Deleted && (t.Status == "new" || t.Status == "plan")
}

func pollKeyboard(t *storage.Ticket) *tgbotapi.InlineKeyboardMarkup {
	label := "👍 Поддержать"
	if n := len(t.Poll.Votes); n > 0 {
		label += " · " + strconv.Itoa(n)
	}
	return keyboard(row(btn(label, fmt.Sprintf("v:%d", t.ID))))
}

func votesWord(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "голос", "голоса", "голосов"))
}

func pollText(t *storage.Ticket) string {
	text := "💡 <b>Идея для бота</b>\n\n" + esc(t.Poll.Text)
	if pollOpen(t) {
		return text + "\n\n<i>Нужно и тебе? Нажми кнопку. Нажмёшь ещё раз — голос снимется.</i>"
	}
	end := "Голосование закончено"
	if t.Status == "done" || t.Status == "no" {
		end = capitalize(ideaStatus[t.Status])
	}
	return text + "\n\n<i>" + end + ", " + votesWord(len(t.Poll.Votes)) + ".</i>"
}

// publishIdea выносит идею на голосование. text — что увидит группа.
func (b *Bot) publishIdea(ctx context.Context, id int, user int64, text string) (*storage.Ticket, error) {
	text = strings.TrimSpace(text)
	switch n := len([]rune(text)); {
	case !b.isAdminID(user):
		return nil, errNoTicket
	case n < 3:
		return nil, apiErr{http.StatusBadRequest, "Напиши, за что голосуем."}
	case n > maxPollText:
		return nil, apiErr{http.StatusBadRequest, fmt.Sprintf("Слишком длинно: можно до %d символов, а у тебя %d.", maxPollText, n)}
	case b.groupID() == 0:
		return nil, apiErr{http.StatusConflict, "Чат группы ещё не настроен."}
	}
	t, err := b.changeTicket(id, func(_ *storage.State, t *storage.Ticket) error {
		switch {
		case t.Kind != kindIdea:
			return errNoTicket
		case t.Deleted:
			return apiErr{http.StatusConflict, "Автор удалил эту идею."}
		case pollOpen(t):
			return apiErr{http.StatusConflict, "Эта идея уже на голосовании."}
		}
		if t.Status != "plan" {
			t.Status = "new"
		}
		t.Poll, t.Wait, t.Archived, t.Unread = &storage.Poll{Text: text}, false, false, true
		return nil
	})
	if err != nil {
		return nil, err
	}
	b.postPoll(ctx, t)
	b.tellAuthor(t, fmt.Sprintf("💡 <b>%s</b>: владелец бота вынес её на голосование группы. Имя автора он не показывает.\n\n%s", ticketTitle(t), esc(text)))
	return t, nil
}

// postPoll пишет о голосовании в группу. В тихие часы сообщение уйдёт утром, и его номер
// бот узнает, когда кто-нибудь нажмёт на кнопку.
func (b *Bot) postPoll(ctx context.Context, t *storage.Ticket) {
	text, kb := pollText(t), pollKeyboard(t)
	if b.quietNow() || b.api == nil {
		b.postGroup(ctx, text, kb)
		return
	}
	msg := tgbotapi.NewMessage(b.groupID(), text)
	msg.ParseMode, msg.DisableWebPagePreview, msg.ReplyMarkup = tgbotapi.ModeHTML, true, *kb
	sent, err := b.sendMessage(msg)
	if err != nil {
		log.Printf("голосование: не отправилось сразу: %v", err)
		b.postGroup(ctx, text, kb) // там повторы и сообщение владельцу, если темы больше нет
		return
	}
	b.addFeed(text, false)
	b.setPollMsg(t.ID, b.groupID(), sent.MessageID)
}

func (b *Bot) setPollMsg(id int, chat int64, msg int) {
	b.store.Update(func(s *storage.State) {
		if t := findTicket(s, id); t != nil && t.Poll != nil {
			t.Poll.ChatID, t.Poll.MsgID = chat, msg
		}
	})
}

// closePoll снимает идею с голосования. Сама идея остаётся в предложке.
func (b *Bot) closePoll(id int, user int64) (*storage.Ticket, error) {
	var old *storage.Ticket
	t, err := b.changeTicket(id, func(_ *storage.State, t *storage.Ticket) error {
		if !b.isAdminID(user) || t.Poll == nil {
			return errNoTicket
		}
		old = copyTicket(t)
		t.Poll = nil
		return nil
	})
	if err == nil {
		old.Archived = true // для сообщения в группе голосование закончено
		b.pollChanged(old)
	}
	return t, err
}

// vote ставит или снимает голос. Возвращает, стоит ли он теперь и сколько всего.
func (b *Bot) vote(id int, user int64) (on bool, total int, err error) {
	err = errNoPoll
	saveErr := b.store.Update(func(s *storage.State) {
		t := findTicket(s, id)
		if t == nil || !pollOpen(t) {
			return
		}
		err = nil
		if i := slices.Index(t.Poll.Votes, user); i >= 0 {
			t.Poll.Votes = slices.Delete(slices.Clone(t.Poll.Votes), i, i+1)
		} else {
			t.Poll.Votes, on = append(slices.Clone(t.Poll.Votes), user), true
		}
		total = len(t.Poll.Votes)
	})
	if err == nil {
		err = saveErr
	}
	if err == nil {
		b.pollLater(id)
	}
	return on, total, err
}

type pollTimers struct {
	mu   sync.Mutex
	wait map[int]bool
	off  bool // только для тестов: обновлять вручную
}

// pollLater обновит счётчик в группе через пару секунд, одним разом для всех голосов подряд.
func (b *Bot) pollLater(id int) {
	b.polls.mu.Lock()
	defer b.polls.mu.Unlock()
	if b.polls.off || b.polls.wait[id] {
		return
	}
	if b.polls.wait == nil {
		b.polls.wait = map[int]bool{}
	}
	b.polls.wait[id] = true
	time.AfterFunc(pollDelay, func() {
		b.polls.mu.Lock()
		delete(b.polls.wait, id)
		b.polls.mu.Unlock()
		b.refreshPoll(id)
	})
}

// refreshPoll приводит сообщение в группе в соответствие с идеей: счётчик, статус, конец голосования.
func (b *Bot) refreshPoll(id int) {
	if t, err := b.ticket(id); err == nil && t.Poll != nil {
		b.drawPoll(t)
	}
}

func (b *Bot) drawPoll(t *storage.Ticket) {
	if b.api == nil || t.Poll.MsgID == 0 {
		return
	}
	edit := tgbotapi.NewEditMessageText(t.Poll.ChatID, t.Poll.MsgID, pollText(t))
	edit.ParseMode, edit.DisableWebPagePreview = tgbotapi.ModeHTML, true
	if pollOpen(t) {
		edit.ReplyMarkup = pollKeyboard(t)
	}
	if _, err := b.api.Request(edit); err != nil && !strings.Contains(err.Error(), "not modified") {
		log.Printf("голосование: сообщение в группе не обновилось: %v", err)
	}
}

// voteCallback — кнопка v:№ под сообщением в группе.
func (b *Bot) voteCallback(cq *tgbotapi.CallbackQuery) string {
	id, _ := strconv.Atoi(strings.TrimPrefix(cq.Data, "v:"))
	if problem := b.memberProblem(cq.From.ID); problem != "" {
		return problem
	}
	if t, err := b.ticket(id); err == nil && t.Poll != nil && t.Poll.MsgID == 0 && cq.Message.Chat.ID == b.groupID() {
		b.setPollMsg(id, cq.Message.Chat.ID, cq.Message.MessageID) // сообщение ушло после тихих часов
	}
	on, total, err := b.vote(id, cq.From.ID)
	switch {
	case err != nil:
		return err.Error()
	case on:
		return "👍 Голос учтён, всего " + strconv.Itoa(total)
	}
	return "Голос снят, осталось " + strconv.Itoa(total)
}

// ---------- приложение ----------

type pollDTO struct {
	ID     int    `json:"id"`
	Text   string `json:"text"`
	Votes  int    `json:"votes"`
	Voted  bool   `json:"voted,omitempty"`
	Status string `json:"status"`
}

func (b *Bot) apiPolls(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	list := []pollDTO{}
	for _, t := range b.ticketsWhere(pollOpen) {
		list = append(list, pollDTO{t.ID, t.Poll.Text, len(t.Poll.Votes), slices.Contains(t.Poll.Votes, u.ID), t.Status})
	}
	slices.SortStableFunc(list, func(x, y pollDTO) int { return y.Votes - x.Votes })
	return map[string]any{"polls": list}, nil
}

func (b *Bot) apiVote(_ context.Context, r *http.Request, u webapp.User) (any, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		return nil, errNoPoll
	}
	on, total, err := b.vote(id, u.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"voted": on, "votes": total}, nil
}

// dropQueuedPoll убирает голосование из отложенных на утро: закрытую идею группе уже не показываем.
func (b *Bot) dropQueuedPoll(id int) {
	data, _ := json.Marshal(fmt.Sprintf("v:%d", id))
	b.store.Update(func(s *storage.State) {
		s.Queued = slices.DeleteFunc(s.Queued, func(q storage.QueuedMsg) bool { return strings.Contains(string(q.KB), string(data)) })
	})
}
