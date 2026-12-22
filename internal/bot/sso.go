package bot

// Автоперезаход в СДО через сессию SSO МИРЭА.

import (
	"context"
	"errors"
	"log"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

const (
	reloginEvery  = 5 * time.Minute // не чаще одной попытки перезахода за это время
	ssoWarnBefore = 24 * time.Hour  // за сколько предупредить, что сессия SSO заканчивается
)

func (b *Bot) cmdSSO(ctx context.Context, m *tgbotapi.Message) {
	if !b.isAdmin(m) {
		return
	}
	value := sdo.ParseSSOValue(m.CommandArguments())
	if value == "" {
		b.reply(m, ssoHelp)
		return
	}
	// Сообщение с cookie сразу удаляем, чтобы оно не висело в переписке.
	if _, err := b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, m.MessageID)); err != nil {
		log.Printf("не удалось удалить сообщение с cookie SSO: %v", err)
	}
	if !m.Chat.IsPrivate() {
		b.send(ctx, b.cfg.AdminID, "⚠️ Cookie SSO нельзя присылать в общий чат! Я попытался удалить сообщение. Выйди из СДО (это завершит ту сессию SSO), войди заново и пришли новую cookie сюда, в личку.")
		return
	}

	text, ok := b.applySSO(ctx, value)
	if ok {
		text += "\n\nСообщение с cookie удалено."
	}
	b.reply(m, text)
}

// applySSO проверяет и сохраняет cookie SSO. Возвращает ответ пользователю и получилось ли.
func (b *Bot) applySSO(ctx context.Context, value string) (string, bool) {
	old := b.sdo.SSO()
	b.sdo.SetSSO(value)
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := b.sdo.SSOPing(checkCtx); err != nil {
		b.sdo.SetSSO(old)
		if errors.Is(err, sdo.ErrSSOExpired) {
			return "❌ С этой cookie SSO не пускает. Проверь, что скопировал значение <code>KEYCLOAK_IDENTITY</code> целиком и что вход в СДО в том окне прошёл.", false
		}
		return "❌ Не удалось проверить SSO: " + esc(err.Error()), false
	}
	b.store.Update(func(s *storage.State) {
		s.SSOIdentity = b.sdo.SSO()
		s.SSODead = false
		s.SSOWarned = false
		s.LastSSOCheck = time.Now()
	})

	text := "✅ SSO подключена."
	if exp := sdo.SSOExpiry(b.sdo.SSO()); !exp.IsZero() {
		text += "\nСессия SSO действует примерно до <b>" + exp.In(b.cfg.Location).Format("02.01.2006 15:04") + "</b> — накануне напомню."
	}
	text += "\nКогда сессия СДО истечёт, я сам зайду заново."

	// Если сессии СДО сейчас нет — заходим сразу.
	if err := b.sdo.Check(checkCtx); errors.Is(err, sdo.ErrSessionExpired) {
		b.reloginMu.Lock()
		b.lastRelogin = time.Time{}
		b.reloginMu.Unlock()
		if b.tryRelogin(ctx) {
			text += "\n\n🔄 Уже зашёл в СДО через SSO — /cookie больше не нужна."
		} else {
			text += "\n\n⚠️ Зайти в СДО через SSO сейчас не получилось. Попробую позже, а пока можно прислать /cookie."
		}
	}
	b.triggerCheck()
	return text, true
}

// tryRelogin пробует зайти в СДО заново через SSO. true — новая сессия СДО готова и сохранена.
func (b *Bot) tryRelogin(ctx context.Context) bool {
	if b.sdo.SSO() == "" {
		return false
	}
	var ssoDead bool
	b.store.View(func(s *storage.State) { ssoDead = s.SSODead })
	if ssoDead {
		return false
	}

	b.reloginMu.Lock()
	defer b.reloginMu.Unlock()
	if !b.lastRelogin.IsZero() && time.Since(b.lastRelogin) < reloginEvery {
		return false
	}
	b.lastRelogin = time.Now()

	rctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := b.sdo.Relogin(rctx); err != nil {
		if errors.Is(err, sdo.ErrSSOExpired) {
			b.markSSODead(ctx)
		} else {
			log.Printf("перезаход в СДО через SSO не удался: %v", err)
		}
		return false
	}

	var wasDead bool
	b.store.Update(func(s *storage.State) {
		s.MoodleSession = b.sdo.Session()
		s.SSOIdentity = b.sdo.SSO() // SSO могла выдать обновлённую cookie
		s.LastRelogin = time.Now()
		s.Week.Relogins++
		wasDead = s.SessionDead
		s.SessionDead = false
	})
	log.Printf("сессия СДО истекла — зашёл заново через SSO")
	if wasDead {
		b.sendAdmin(ctx, "✅ Зашёл в СДО заново через SSO — сессия снова работает.")
	}
	return true
}

// checkSSO проверяет, жива ли сессия SSO, и заранее предупреждает, что она заканчивается.
func (b *Bot) checkSSO(ctx context.Context) {
	if b.sdo.SSO() == "" {
		return
	}
	var dead bool
	b.store.View(func(s *storage.State) { dead = s.SSODead })
	if dead {
		return // уже предупредили; оживить можно только новой cookie через /sso
	}

	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	err := b.sdo.SSOPing(cctx)
	if errors.Is(err, sdo.ErrSSOExpired) {
		b.markSSODead(ctx)
		return
	}
	if err != nil {
		b.handleErr(ctx, "SSO", err)
		return
	}
	b.clearErr(ctx, "SSO", false)

	exp := sdo.SSOExpiry(b.sdo.SSO())
	var warn bool
	b.store.Update(func(s *storage.State) {
		s.SSOIdentity = b.sdo.SSO()
		s.LastSSOCheck = time.Now()
		if !exp.IsZero() && time.Until(exp) < ssoWarnBefore && !s.SSOWarned {
			s.SSOWarned = true
			warn = true
		}
	})
	if warn {
		b.sendAdmin(ctx, "⏳ Сессия SSO закончится примерно <b>"+exp.In(b.cfg.Location).Format("02.01 в 15:04")+
			"</b>. После этого перезайти в СДО сам я не смогу. Обнови её заранее:\n\n"+ssoHelp)
	}
}

// markSSODead запоминает, что сессия SSO умерла, и один раз сообщает об этом владельцу.
func (b *Bot) markSSODead(ctx context.Context) {
	var notify bool
	b.store.Update(func(s *storage.State) {
		notify = !s.SSODead
		s.SSODead = true
	})
	if notify {
		log.Printf("сессия SSO истекла")
		b.sendAdmin(ctx, "🔐 <b>Сессия SSO истекла.</b>\nПока жива сессия СДО, всё работает, но когда она закончится, зайти сам я уже не смогу.\n\n"+ssoHelp)
	}
}

// ssoStatus — строка для /status. Вызывается внутри store.View.
func (b *Bot) ssoStatus(s *storage.State) string {
	if b.sdo.SSO() == "" {
		return "не подключён (/sso)"
	}
	if s.SSODead {
		return "❌ сессия SSO истекла (пришли /sso)"
	}
	t := "✅ включён"
	if exp := sdo.SSOExpiry(b.sdo.SSO()); !exp.IsZero() {
		t += ", SSO до " + exp.In(b.cfg.Location).Format("02.01 15:04")
	}
	if !s.LastRelogin.IsZero() {
		t += ", последний перезаход " + s.LastRelogin.In(b.cfg.Location).Format("02.01 15:04")
	}
	return t
}
