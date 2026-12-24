package bot

// Настройки, которые владелец меняет в приложении: староста и зам, тихие часы, виды сообщений в группу.
// Они важнее значений из .env и действуют сразу, без перезапуска.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"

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

	maxEditors = 20
)

// groupKinds — виды сообщений в группу, которые можно выключить.
var groupKinds = []struct{ id, title, text string }{
	{muteNew, "Новые задания", "Когда в СДО появилось задание или тест"},
	{muteMoved, "Переносы сроков", "Когда преподаватель сдвинул срок в СДО"},
	{muteRemind, "Напоминания о дедлайнах", "За 7 дней, 3 дня, день, 3 часа и час"},
	{muteExams, "Зачёты и экзамены", "За 7 дней, 3 дня и накануне"},
	{muteSchedule, "Изменения расписания", "Только на сегодня и завтра"},
}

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

// muted — владелец выключил такие сообщения в группу.
func (b *Bot) muted(kind string) bool { return b.prefs().Muted[kind] }

func (b *Bot) mutedKinds() []string {
	list := []string{}
	for _, k := range groupKinds {
		if b.muted(k.id) {
			list = append(list, k.id)
		}
	}
	return list
}

// saveSettings меняет настройки. fn получает копию: старые списки могут читать прямо сейчас.
func (b *Bot) saveSettings(fn func(s *storage.Settings)) error {
	return b.store.Update(func(s *storage.State) {
		next := s.Settings
		fn(&next)
		s.Settings = next
		b.applySettings(next)
	})
}

// ---------- приложение ----------

type personDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (b *Bot) apiSettings(context.Context, *http.Request, webapp.User) (any, error) {
	p := b.prefs()
	from, to := b.quietHours()
	kinds := []map[string]any{}
	for _, k := range groupKinds {
		kinds = append(kinds, map[string]any{"id": k.id, "title": k.title, "text": k.text, "on": !b.muted(k.id)})
	}
	people := []personDTO{}
	for _, e := range b.editors() {
		if e.Name == "" { // из .env известен только номер
			e.Name, _ = b.memberName(e.ID)
		}
		people = append(people, personDTO{e.ID, e.Name})
	}
	return map[string]any{
		"editors": people, "suggest": b.suggestEditors(),
		"quietOn": from != to, "from": clockText(from), "to": clockText(to),
		"kinds": kinds, "changed": p.Editors != nil || p.Quiet != nil || len(b.mutedKinds()) > 0,
	}, nil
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
			list = append(list, personDTO{a.User.ID, userName(a.User)})
		}
	}
	return list
}

// apiSaveSettings меняет что-то одно и возвращает все настройки заново.
func (b *Bot) apiSaveSettings(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		Quiet *string         `json:"quiet"` // «23:00-08:00» или «off»
		Kinds map[string]bool `json:"kinds"` // вид сообщений → включён
		Add   string          `json:"add"`   // Telegram ID нового старосты или зама
		Drop  int64           `json:"drop"`
		Reset bool            `json:"reset"` // вернуть всё как в .env
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	bad := func(msg string) (any, error) { return nil, apiErr{http.StatusBadRequest, msg} }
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
		muted := map[string]bool{}
		for _, k := range groupKinds {
			on, given := in.Kinds[k.id]
			if given && !on || !given && b.muted(k.id) {
				muted[k.id] = true
			}
		}
		change = func(s *storage.Settings) { s.Muted = muted }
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
		list = append(list, storage.Editor{ID: id, Name: name})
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
