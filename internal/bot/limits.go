package bot

// Защита от перегрузки: сколько действий подряд можно одному человеку и сколько больших запросов
// бот держит в памяти одновременно. Всё это живёт только в памяти, после перезапуска счёт начинается заново.

import (
	"context"
	"net/http"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// rate — запас действий и как часто он пополняется на одно.
type rate struct {
	burst int
	every time.Duration
}

var (
	webRate  = rate{120, 500 * time.Millisecond} // запросы приложения: открытое само спрашивает бота раз в 3 секунды
	chatRate = rate{20, time.Second}             // команды, сообщения в личке и нажатия кнопок
	fileRate = rate{30, 3 * time.Second}         // файлы, которые бот присылает человеку
)

// pace следит, чтобы один человек не занимал бота слишком частыми действиями.
type pace struct {
	mu   sync.Mutex
	next map[int64]time.Time // когда запас человека снова станет полным
}

func (p *pace) allow(id int64, r rate, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.next) > 1000 {
		for k, t := range p.next {
			if !t.After(now) {
				delete(p.next, k)
			}
		}
	}
	full := p.next[id]
	if full.Before(now) {
		full = now
	}
	full = full.Add(r.every)
	if full.Sub(now) > time.Duration(r.burst)*r.every {
		return false
	}
	if p.next == nil {
		p.next = map[int64]time.Time{}
	}
	p.next[id] = full
	return true
}

// tooFast — человек пишет или нажимает кнопки слишком часто, такое пропускаем. Обычная переписка группы
// не считается, а старосте и заму можно прислать много файлов сразу.
func (b *Bot) tooFast(upd tgbotapi.Update) bool {
	var from *tgbotapi.User
	switch m := upd.Message; {
	case m != nil && (m.Chat.IsPrivate() || m.IsCommand()):
		from = m.From
	case upd.CallbackQuery != nil:
		from = upd.CallbackQuery.From
	}
	return from != nil && !b.isEditorID(from.ID) && !b.chatPace.allow(from.ID, chatRate, time.Now())
}

const (
	maxHeavy  = 4                // больших запросов сразу на всех
	heavyWait = 20 * time.Second // сколько запрос ждёт своей очереди
)

var errBusy = apiErr{http.StatusServiceUnavailable, "Бот сейчас занят. Попробуй ещё раз через минуту."}

// heavyGate пускает большие запросы (картинки) по очереди: от одного человека по одному, всего не больше maxHeavy.
type heavyGate struct {
	mu   sync.Mutex
	busy map[int64]bool
}

func (g *heavyGate) take(id int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy[id] || len(g.busy) >= maxHeavy {
		return false
	}
	if g.busy == nil {
		g.busy = map[int64]bool{}
	}
	g.busy[id] = true
	return true
}

// enter ждёт очереди. После работы нужно вызвать leave.
func (g *heavyGate) enter(ctx context.Context, id int64) (leave func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, heavyWait)
	defer cancel()
	for !g.take(id) {
		select {
		case <-ctx.Done():
			return nil, errBusy
		case <-time.After(50 * time.Millisecond):
		}
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.busy, id)
	}, nil
}
