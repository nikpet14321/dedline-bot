package bot

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// telegramTimeout больше, чем ожидание новых сообщений (60 секунд): без него оборванная связь могла бы держать бота вечно.
const telegramTimeout = 100 * time.Second

// quietClient ходит в Telegram и убирает токен бота из ошибок. Токен стоит прямо в адресе запроса,
// а ошибки сети этот адрес повторяют: без замены он попал бы в журнал и даже в ответ в чате.
type quietClient struct {
	http  tgbotapi.HTTPClient
	token string
}

func (c quietClient) Do(r *http.Request) (*http.Response, error) {
	resp, err := c.http.Do(r)
	return resp, hideToken(err, c.token)
}

func hideToken(err error, token string) error {
	if err == nil || token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	var ue *url.Error
	if errors.As(err, &ue) && !strings.Contains(ue.Err.Error(), token) {
		return &url.Error{Op: ue.Op, URL: strings.ReplaceAll(ue.URL, token, "…"), Err: ue.Err}
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "…"))
}

func newTelegram(token string) (*tgbotapi.BotAPI, error) {
	api, err := tgbotapi.NewBotAPIWithClient(token, tgbotapi.APIEndpoint, quietClient{&http.Client{Timeout: telegramTimeout}, token})
	return api, hideToken(err, token) // если адрес не собрался из-за опечатки в токене, ошибка приходит мимо клиента
}
