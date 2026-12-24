package bot

// Аптайм бота и перерывы в работе (ноутбук-сервер выключили или он уснул).

import (
	"context"
	"fmt"
	"time"

	"dedline-bot/internal/storage"
)

// downtimeGap — сколько бот должен молчать, чтобы это считалось перерывом в работе.
// Проверки идут примерно раз в 10 минут, так что 30 минут тишины — это не случайность.
const downtimeGap = 30 * time.Minute

// touchAlive отмечает, что бот жив. Если с прошлой отметки прошло больше downtimeGap —
// бот не работал (выключен или сервер спал): запоминаем перерыв и пишем владельцу.
func (b *Bot) touchAlive(ctx context.Context) {
	now := b.now()
	var from time.Time
	b.store.Update(func(s *storage.State) {
		if !s.LastAlive.IsZero() && now.Sub(s.LastAlive) > downtimeGap {
			from = s.LastAlive
			s.LastDownFrom, s.LastDownTo = s.LastAlive, now
			s.Week.Downtimes++
			s.Week.DowntimeSec += int64(now.Sub(s.LastAlive).Seconds())
		}
		s.LastAlive = now
	})
	if !from.IsZero() {
		b.noticeOwner(ctx, tellDown, fmt.Sprintf("🔌 Я снова на связи. Не работал %s (≈ %s): сервер был выключен или спал.\nНапоминания пришлю по текущим срокам, новое в СДО и расписании сейчас проверю.",
			downSpan(from, now, b.cfg.Location), humanLeft(now.Sub(from))), nil)
	}
}

// downSpan — «с 13.12 02:10 до 09:40» или «с 12.12 23:00 до 14.12 09:40».
func downSpan(from, to time.Time, loc *time.Location) string {
	from, to = from.In(loc), to.In(loc)
	if from.Format("20060102") == to.Format("20060102") {
		return fmt.Sprintf("с %s до %s", from.Format("02.01 15:04"), to.Format("15:04"))
	}
	return fmt.Sprintf("с %s до %s", from.Format("02.01 15:04"), to.Format("02.01 15:04"))
}

// uptimeLines — строки для /status.
func (b *Bot) uptimeLines(s *storage.State) string {
	loc := b.cfg.Location
	t := ""
	if !b.started.IsZero() {
		t += fmt.Sprintf("Работаю без перезапуска: %s (с %s)\n", humanLeft(b.now().Sub(b.started)), b.started.In(loc).Format("02.01 15:04"))
	}
	if !s.LastDownFrom.IsZero() {
		t += fmt.Sprintf("Последний перерыв: %s (≈ %s)\n", downSpan(s.LastDownFrom, s.LastDownTo, loc), humanLeft(s.LastDownTo.Sub(s.LastDownFrom)))
	} else {
		t += "Перерывов в работе не было\n"
	}
	return t
}

func (b *Bot) lastDownText() string {
	var from, to time.Time
	b.store.View(func(s *storage.State) { from, to = s.LastDownFrom, s.LastDownTo })
	if from.IsZero() {
		return "—"
	}
	return downSpan(from, to, b.cfg.Location)
}
