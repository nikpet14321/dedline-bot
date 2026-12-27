package bot

import (
	"context"
	"net/http"

	"dedline-bot/internal/webapp"
)

// version — номер версии бота, его видно в приложении внизу вкладки «Ещё». Увеличивай с каждым заметным обновлением
// и дописывай, что изменилось, в начало releases.
const version = "1.9"

// built — когда собрали бота. Подставляет deploy/build.sh, при сборке без него пусто.
var built string

// release — что изменилось в версии. Приложение один раз показывает это после обновления.
type release struct {
	version string
	all     []string // видят все, поэтому без имён и внутренних подробностей
	owner   []string // видит только владелец бота
}

// releases — от новых к старым.
var releases = []release{
	{"1.9", []string{
		"Поиск находит дедлайны и файлы, а не только предметы и преподавателей. Лупа теперь есть и на вкладках «Дедлайны» и «Файлы».",
		"После обновления бот показывает, что в нём изменилось. Перечитать можно в «Ещё» → «Версия бота».",
	}, []string{
		"В «Состоянии бота» сразу видно, всё ли в порядке, и сколько запросов к ИИ ушло за день.",
	}},
	{"1.8", []string{
		"У дедлайнов видно, как их сдавать: лично, из дома или загрузить и защитить. По этому есть фильтр.",
		"О сроках работ, которые сдают только лично, бот не напоминает. Новые задания и переносы присылает как раньше.",
		"Раздел «Как сдавать» во вкладке «Ещё»: что преподаватели принимают лично, а что из дома.",
	}, []string{
		"Роли старосты и замов, опрос старосте о сдаче работ.",
	}},
	{"1.5", []string{
		"Видно, сколько запросов к ИИ осталось на сегодня.",
		"Когда тебе ответили в поддержке или предложке, в приложении появляется плашка.",
	}, nil},
}

type releaseDTO struct {
	Version string   `json:"version"`
	Items   []string `json:"items"`
	Owner   []string `json:"owner,omitempty"`
}

func (b *Bot) apiReleases(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	list := []releaseDTO{}
	for _, r := range releases {
		d := releaseDTO{Version: r.version, Items: r.all}
		if b.isAdminID(u.ID) {
			d.Owner = r.owner
		}
		list = append(list, d)
	}
	return map[string]any{"list": list}, nil
}
