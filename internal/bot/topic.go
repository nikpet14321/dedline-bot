package bot

// Тема группы, в которую пишет бот, и переезд группы на новый ID.
//
// Библиотека Telegram о темах не знает, поэтому номер темы достаём из обновлений сами (parseUpdates)
// и сами добавляем его к сообщениям (sendMessage). Там же — то, чего она не знает о стикерах.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

// topicRef — тема, из которой пришло сообщение. ID 0 — вне тем или в общей теме.
type topicRef struct {
	ID   int
	Name string // бывает не всегда
}

type update struct {
	tgbotapi.Update
	topic topicRef
}

func parseUpdates(data []byte) ([]update, error) {
	var ups []tgbotapi.Update
	var raw []struct {
		Message struct {
			Thread  int  `json:"message_thread_id"`
			IsTopic bool `json:"is_topic_message"` // без него это ветка ответов, а не тема
			ReplyTo struct {
				Created struct {
					Name string `json:"name"`
				} `json:"forum_topic_created"`
			} `json:"reply_to_message"`
			Sticker struct {
				Thumbnail *tgbotapi.PhotoSize `json:"thumbnail"` // библиотека ждёт старое имя поля, thumb
				IsVideo   bool                `json:"is_video"`
			} `json:"sticker"`
		} `json:"message"`
	}
	if err := json.Unmarshal(data, &ups); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := make([]update, len(ups))
	for i, u := range ups {
		out[i].Update = u
		if m := raw[i].Message; m.IsTopic {
			out[i].topic = topicRef{m.Thread, m.ReplyTo.Created.Name}
		}
		if u.Message != nil && u.Message.Sticker != nil {
			st, more := u.Message.Sticker, raw[i].Message.Sticker
			if more.Thumbnail != nil {
				st.Thumbnail = more.Thumbnail
			}
			st.IsAnimated = st.IsAnimated || more.IsVideo // нам важно одно: картинка это или движется
		}
	}
	return out, nil
}

// updates получает обновления, пока не отменят ctx.
func (b *Bot) updates(ctx context.Context) <-chan update {
	ch := make(chan update, 100)
	go func() {
		cfg := tgbotapi.NewUpdate(0)
		cfg.Timeout = 60
		for ctx.Err() == nil {
			var ups []update
			resp, err := b.api.Request(cfg)
			if err == nil {
				ups, err = parseUpdates(resp.Result)
			}
			if err != nil {
				log.Printf("обновления Telegram: %s, повторю через 3 секунды", strings.ReplaceAll(err.Error(), b.api.Token, "…"))
				time.Sleep(3 * time.Second)
				continue
			}
			for _, u := range ups {
				cfg.Offset = u.UpdateID + 1
				select {
				case ch <- u:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch
}

// ---------- тема ----------

// topic — тема группы, в которую пишет бот. ID 0 — тема не выбрана.
func (b *Bot) topic() (t topicRef) {
	group := b.groupID()
	b.store.View(func(s *storage.State) {
		if s.TopicID != 0 && s.TopicChat == group {
			t = topicRef{s.TopicID, s.TopicName}
		}
	})
	return t
}

// sendMessage отправляет сообщение; в группу — только в выбранную тему.
func (b *Bot) sendMessage(msg tgbotapi.MessageConfig) (tgbotapi.Message, error) {
	inGroup := msg.ChatID != 0 && msg.ChatID == b.groupID()
	sent, err := b.sendTo(msg, inGroup)
	if inGroup && b.noticeMove(err) {
		msg.ChatID, msg.ReplyToMessageID = b.groupID(), 0
		sent, err = b.sendTo(msg, true)
	}
	return sent, err
}

func (b *Bot) sendTo(msg tgbotapi.MessageConfig, inGroup bool) (tgbotapi.Message, error) {
	topic := topicRef{}
	if inGroup {
		topic = b.topic()
	}
	if topic.ID == 0 {
		return b.api.Send(msg)
	}
	p := tgbotapi.Params{}
	p.AddNonZero64("chat_id", msg.ChatID)
	p.AddNonZero("message_thread_id", topic.ID)
	p.AddNonZero("reply_to_message_id", msg.ReplyToMessageID)
	p.AddNonEmpty("text", msg.Text)
	p.AddNonEmpty("parse_mode", msg.ParseMode)
	p.AddBool("disable_web_page_preview", msg.DisableWebPagePreview)
	p.AddBool("disable_notification", msg.DisableNotification)
	if err := p.AddInterface("reply_markup", msg.ReplyMarkup); err != nil {
		return tgbotapi.Message{}, err
	}
	resp, err := b.api.MakeRequest("sendMessage", p)
	if err != nil {
		return tgbotapi.Message{}, err
	}
	var sent tgbotapi.Message
	err = json.Unmarshal(resp.Result, &sent)
	return sent, err
}

// topicGone — тему удалили или закрыли, писать в неё нельзя.
func topicGone(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "thread not found") || strings.Contains(s, "TOPIC_CLOSED") || strings.Contains(s, "TOPIC_DELETED")
}

// seenByGroup — ответ на это сообщение увидит вся группа: оно написано в группе и там, куда бот пишет.
func (b *Bot) seenByGroup(m *tgbotapi.Message) bool {
	if m.Chat.ID != b.groupID() {
		return false
	}
	t := b.topic()
	return t.ID == 0 || t.ID == b.from.ID
}

// cmdTopic: владелец пишет /topic внутри темы, и дальше бот пишет в группе только туда. /topic off — отменить.
func (b *Bot) cmdTopic(ctx context.Context, m *tgbotapi.Message) {
	if !b.isAdmin(m) {
		return
	}
	const how = "Открой в группе нужную тему, например «Дедлайны», и напиши эту команду там: /topic"
	if m.Chat.IsPrivate() {
		text := "Тема не выбрана, пишу в общий чат группы. " + how
		if t := b.topic(); t.ID != 0 {
			text = "В группе я пишу только в тему " + t.label() + ". Чтобы сменить её, напиши /topic в другой теме. Чтобы снова писать в общий чат, напиши в группе /topic off"
		}
		b.reply(m, text)
		return
	}
	if m.Chat.ID != b.groupID() {
		b.findGroup() // темы могли только что включить, и у группы сменился ID
	}
	if m.Chat.ID != b.groupID() {
		b.reply(m, "Это не та группа, что в GROUP_CHAT_ID. Узнать её ID: /chatid")
		return
	}
	off := strings.EqualFold(strings.TrimSpace(m.CommandArguments()), "off")
	if !off && b.from.ID == 0 {
		b.reply(m, "Это общий чат, а не тема. "+how)
		return
	}
	old, next := b.topic(), b.from
	if off {
		next = topicRef{}
	}
	if err := b.store.Update(func(s *storage.State) {
		s.TopicChat, s.TopicID, s.TopicName = m.Chat.ID, next.ID, next.Name
	}); err != nil {
		log.Printf("тема: %v", err)
		b.reply(m, "❌ Не получилось сохранить. Попробуй ещё раз.")
		return
	}
	text := "✅ Теперь в группе я пишу только сюда. На команды из других тем отвечаю в личку."
	if off {
		text = "✅ Снова пишу в общий чат группы."
	}
	if old.ID != next.ID {
		if answer, ok := b.repin(ctx); !ok {
			text += "\n\n" + answer
		}
	}
	b.reply(m, text)
}

func (t topicRef) label() string {
	if t.Name != "" {
		return "«" + esc(t.Name) + "»"
	}
	return fmt.Sprintf("№%d", t.ID)
}

// ---------- переезд группы ----------

// groupID — ID чата группы. Когда обычная группа становится супергруппой (например, в ней включили темы),
// Telegram меняет ID; тогда вместо числа из .env берём новое.
func (b *Bot) groupID() int64 {
	if id := b.moved.Load(); id != 0 {
		return id
	}
	return b.cfg.GroupChatID
}

func (b *Bot) loadMove() {
	b.store.View(func(s *storage.State) {
		if s.GroupTo != 0 && s.GroupFrom == b.cfg.GroupChatID {
			b.moved.Store(s.GroupTo)
		}
	})
}

// noticeMove запоминает новый ID, если Telegram ответил, что группа переехала.
func (b *Bot) noticeMove(err error) bool {
	var te *tgbotapi.Error
	if !errors.As(err, &te) || te.MigrateToChatID == 0 {
		return false
	}
	b.groupMoved(te.MigrateToChatID)
	return true
}

func (b *Bot) groupMoved(to int64) {
	if to == 0 || b.moved.Swap(to) == to {
		return
	}
	if err := b.store.Update(func(s *storage.State) { s.GroupFrom, s.GroupTo = b.cfg.GroupChatID, to }); err != nil {
		log.Printf("переезд группы: %v", err)
	}
	log.Printf("группа стала супергруппой, новый ID: %d", to)
	b.sendAdmin(context.Background(), fmt.Sprintf("ℹ️ Группа стала супергруппой, и Telegram сменил её ID. Я его уже запомнил. На всякий случай впиши в .env: <code>GROUP_CHAT_ID=%d</code>\n\nЧтобы я писал только в одну тему, напиши в ней /topic", to))
}

// findGroup проверяет, не переехала ли группа, пока бот был выключен. «Печатает…» никого не будит.
func (b *Bot) findGroup() {
	if group := b.groupID(); group != 0 {
		_, err := b.api.Request(tgbotapi.NewChatAction(group, tgbotapi.ChatTyping))
		b.noticeMove(err)
	}
}
