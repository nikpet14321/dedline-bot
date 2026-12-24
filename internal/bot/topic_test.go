package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

func TestParseUpdates(t *testing.T) {
	ups, err := parseUpdates([]byte(`[
		{"update_id":1,"message":{"message_id":9,"message_thread_id":7,"is_topic_message":true,"text":"/topic","chat":{"id":-5,"type":"supergroup"},
			"reply_to_message":{"message_id":7,"forum_topic_created":{"name":"Дедлайны","icon_color":1}}}},
		{"update_id":2,"message":{"message_id":10,"message_thread_id":8,"text":"ветка ответов","chat":{"id":-5,"type":"supergroup"}}},
		{"update_id":3,"callback_query":{"id":"q","data":"menu"}}]`))
	if err != nil || len(ups) != 3 {
		t.Fatalf("%v %v", ups, err)
	}
	if ups[0].topic != (topicRef{7, "Дедлайны"}) || ups[0].Message.Text != "/topic" || ups[1].topic.ID != 0 || ups[2].CallbackQuery == nil {
		t.Errorf("%+v", ups)
	}
	if _, err := parseUpdates([]byte(`{}`)); err == nil {
		t.Error("мусор принят")
	}
}

func TestTopic(tt *testing.T) {
	t := newFilesTest(tt)
	ctx := context.Background()
	in := func(topic, from int64, s string) string {
		t.b.from = topicRef{ID: int(topic)}
		if topic == 7 {
			t.b.from.Name = "Дедлайны"
		}
		return t.msg(from, tgbotapi.Message{Text: s, Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}})
	}
	group := fmt.Sprintf("sendMessage|%d|", groupID)
	post := func() string { t.b.sendGroup(ctx, "новость"); return t.take() }
	t.take()

	// Пока тема не выбрана, всё как раньше.
	if got := post(); !strings.Contains(got, group) || strings.Contains(got, "тема") {
		t.Errorf("без темы: %s", got)
	}
	if got := in(7, 11, "/topic"); got != "" { // не владелец
		t.Errorf("тему выбрал не владелец: %s", got)
	}
	t.want(in(0, adminID, "/topic"), group, "общий чат, а не тема")

	// Выбор темы: закреп переезжает, рассылка и ответы — только туда.
	got := in(7, adminID, "/topic")
	t.want(got, "Теперь в группе я пишу только сюда", "pinChatMessage|")
	if n := strings.Count(got, group); n != 2 || strings.Count(got, "|тема 7") != n { // закреп и ответ
		t.Errorf("мимо темы: %s", got)
	}
	t.want(post(), group, "новость", "|тема 7")
	t.want(in(7, 11, "/deadlines"), group, "|тема 7")
	for _, topic := range []int64{0, 3} { // из других мест — в личку
		if got := in(topic, 11, "/deadlines"); !strings.Contains(got, "sendMessage|11|") || strings.Contains(got, group) {
			t.Errorf("ответ из темы %d: %s", topic, got)
		}
	}
	t.want(t.msg(adminID, tgbotapi.Message{Text: "/topic"}), "«Дедлайны»")
	t.want(t.msg(adminID, tgbotapi.Message{Text: "/status"}), "Тема: «Дедлайны»")

	// Общий дедлайн из другой темы группа увидит в своей.
	t.want(in(3, 10, "/add завтра Физика: общий"), "sendMessage|10|", group, "Новый дедлайн", "|тема 7")
	if got := in(7, 10, "/add завтра Физика: ещё"); strings.Contains(got, "Новый дедлайн") {
		t.Errorf("написал дважды: %s", got)
	}

	// Тему удалили: сообщение уходит владельцу.
	t.fail["sendMessage "+fmt.Sprint(groupID)] = `{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`
	t.want(post(), fmt.Sprintf("sendMessage|%d|", adminID), "закрыли или удалили", "новость")
	delete(t.fail, "sendMessage "+fmt.Sprint(groupID))

	t.want(in(3, adminID, "/topic off"), "Снова пишу в общий чат")
	if got := post(); strings.Contains(got, "|тема") {
		t.Errorf("после отмены: %s", got)
	}
}

// Группа стала супергруппой: бот узнаёт новый ID из ошибки или из обновления и дальше пишет туда.
func TestGroupMoved(tt *testing.T) {
	const next = -1001234567890
	moved := fmt.Sprintf(`{"ok":false,"error_code":400,"description":"Bad Request: group chat was upgraded to a supergroup chat","parameters":{"migrate_to_chat_id":%d}}`, next)
	to := fmt.Sprintf("sendMessage|%d|", next)
	for name, move := range map[string]func(t *filesTest) string{
		"отправка": func(t *filesTest) string { t.b.sendGroup(context.Background(), "новость"); return t.take() },
		"закреп":   func(t *filesTest) string { t.b.updatePinned(context.Background()); return t.take() },
		"запуск": func(t *filesTest) string {
			t.b.findGroup()
			t.b.sendGroup(context.Background(), "новость")
			return t.take()
		},
		"обновление": func(t *filesTest) string {
			t.b.handleMessage(context.Background(), &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: groupID, Type: "group"}, MigrateToChatID: next})
			t.b.sendGroup(context.Background(), "новость")
			return t.take()
		},
		"/topic": func(t *filesTest) string {
			t.b.from = topicRef{ID: 7}
			got := t.msg(adminID, tgbotapi.Message{Text: "/topic", Chat: &tgbotapi.Chat{ID: next, Type: "supergroup"}})
			t.want(got, "только сюда", "|тема 7")
			return got
		},
	} {
		tt.Run(name, func(tt *testing.T) {
			t := newFilesTest(tt)
			t.b.store.Update(func(s *storage.State) { s.PinnedChat, s.PinnedID = groupID, 3 })
			for _, m := range []string{"sendMessage", "sendChatAction", "editMessageText"} {
				t.fail[fmt.Sprintf("%s %d", m, groupID)] = moved
			}
			t.take()
			t.want(move(t), to, fmt.Sprintf("GROUP_CHAT_ID=%d", next))
			if t.b.groupID() != next {
				t.Error("не запомнил")
			}
			t.b.updatePinned(context.Background())
			t.b.store.View(func(s *storage.State) {
				if s.PinnedChat != next || s.GroupFrom != groupID || s.GroupTo != next {
					t.Errorf("состояние: %d %d %d", s.PinnedChat, s.GroupFrom, s.GroupTo)
				}
			})
			// После перезапуска помнит; если в .env вписали новый ID, запись больше не нужна.
			b := &Bot{cfg: t.b.cfg, store: t.b.store}
			if b.loadMove(); b.groupID() != next {
				t.Error("забыл после перезапуска")
			}
		})
	}
}
