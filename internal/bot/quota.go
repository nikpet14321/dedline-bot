package bot

// Сколько обращений к ИИ осталось человеку на сегодня. Каждый видит только свой остаток, а когда их остаётся
// ровно warnLeftAt, бот один раз пишет об этом в личку.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dedline-bot/internal/storage"
)

// На что ушло обращение к ИИ: у каждого вида свой счёт.
const (
	parseKind   = "" // дедлайн обычным текстом
	askKind     = "ask"
	supportKind = "support"
	ruleKind    = "rule" // фраза о том, как сдавать
)

const warnLeftAt = 5

// quota — остаток на сегодня. Пустая — ИИ не понадобился или лимит уже закончился.
type quota struct {
	kind        string
	left, limit int
	warn        bool // этим обращением человек дошёл ровно до warnLeftAt
}

func (b *Bot) aiKey(user int64, kind string) string {
	key := b.now().Format(dateKey) + "|" + strconv.FormatInt(user, 10)
	if kind != "" {
		key += "|" + kind
	}
	return key
}

// quotaIn считает остаток. Если на всю группу осталось меньше, чем у человека, показываем меньшее число.
// Вызывать под блокировкой состояния.
func (b *Bot) quotaIn(s *storage.State, user int64, kind string, limit int) quota {
	left := min(limit-s.AIParsed[b.aiKey(user, kind)], b.aiLimit()-b.aiUsed(s))
	return quota{kind: kind, left: max(left, 0), limit: limit}
}

func (b *Bot) quotaOf(user int64, kind string, limit int) (q quota) {
	b.store.View(func(s *storage.State) { q = b.quotaIn(s, user, kind, limit) })
	return q
}

// line — строка под ответом бота.
func (q quota) line() string {
	if q.limit == 0 {
		return ""
	}
	what := "вопросов к ИИ"
	switch q.kind {
	case parseKind:
		what = "дедлайнов обычным текстом"
	case ruleKind:
		what = "фраз о сдаче"
	}
	return fmt.Sprintf("\n\n<i>Сегодня осталось %s: %d из %d.</i>", what, q.left, q.limit)
}

// warnLeft предупреждает человека в личку, что обращений осталось мало.
func (b *Bot) warnLeft(ctx context.Context, user int64, q quota) {
	if !q.warn {
		return
	}
	text := fmt.Sprintf("⏳ На сегодня осталось <b>%d</b> вопросов к ИИ. Завтра снова будет %d.", q.left, q.limit)
	switch q.kind {
	case parseKind:
		text = fmt.Sprintf("⏳ Сегодня обычным текстом можно добавить ещё <b>%d</b> дедлайнов. Завтра снова будет %d, а команда /add этот лимит не тратит.", q.left, q.limit)
	case ruleKind:
		text = fmt.Sprintf("⏳ Сегодня ИИ разберёт ещё <b>%d</b> фраз о сдаче. Завтра снова будет %d, а кнопки в опросе этот лимит не тратят.", q.left, q.limit)
	}
	b.send(ctx, user, text)
}

// aiStatus — расход ИИ за сегодня для владельца: сколько всего и на что. Кто именно спрашивал, не показываем.
// Вызывать под блокировкой состояния.
func (b *Bot) aiStatus(s *storage.State) (sum statusRow, rows []statusRow) {
	used, limit := b.aiUsed(s), b.aiLimit()
	sum = statusRow{"Запросы к ИИ сегодня", fmt.Sprintf("%d из %d", used, limit), ""}
	switch {
	case b.ai == nil:
		sum.Value = "ИИ не подключён"
	case !b.aiOn():
		sum.Value = fmt.Sprintf("ИИ выключен, было %d", used)
	case used >= limit:
		sum.Tone = "bad"
	}
	byKind, day := map[string]int{}, b.now().Format(dateKey)
	for k, n := range s.AIParsed {
		if p := strings.SplitN(k, "|", 3); p[0] == day { // день|человек|вид, у дедлайнов вида нет
			byKind[strings.Join(p[min(len(p), 2):], "")] += n
		}
	}
	for _, x := range [][2]string{{askKind, "Вопросы"}, {parseKind, "Дедлайны обычным текстом"}, {ruleKind, "Правила «Как сдавать»"}, {supportKind, "Поддержка"}} {
		if n := byKind[x[0]]; n > 0 {
			rows = append(rows, statusRow{x[1], strconv.Itoa(n), ""})
		}
	}
	return sum, rows
}
