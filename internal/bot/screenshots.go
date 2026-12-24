package bot

// Скриншоты в поддержке и предложке. Картинку хранит Telegram, в state.json лежит только ссылка на неё (file_id).

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const (
	maxPhoto     = 3 << 20  // картинка из приложения: там она уже уменьшена
	maxPhotoBody = 5 << 20  // она же в запросе (base64)
	maxPhotoLoad = 10 << 20 // больше Telegram фотографий не хранит
)

// said — что написал человек: текст, скриншот или всё вместе.
type said struct {
	text  string
	photo string // file_id
	data  []byte // картинка из приложения, которую ещё надо загрузить в Telegram
}

func (m said) hasPhoto() bool { return m.photo != "" || m.data != nil }

// msgText — текст сообщения для человека; у скриншота без подписи он свой.
func msgText(m storage.TicketMsg) string {
	switch {
	case m.Photo == "":
		return m.Text
	case m.Text == "":
		return "🖼 Скриншот"
	}
	return "🖼 " + m.Text
}

// sendShot присылает скриншот отдельным сообщением перед текстом: подпись у фото намного короче.
func (b *Bot) sendShot(chat int64, t *storage.Ticket) {
	last := t.Msgs[len(t.Msgs)-1]
	if last.Photo == "" || b.api == nil || chat == 0 {
		return
	}
	p := tgbotapi.NewPhoto(chat, tgbotapi.FileID(last.Photo))
	p.Caption = "🖼 " + ticketTitle(t)
	if _, err := b.api.Send(p); err != nil {
		log.Printf("поддержка: %s: скриншот не отправился: %v", strings.ToLower(ticketTitle(t)), err)
	}
}

// ---------- из приложения ----------

// readPhoto достаёт картинку из запроса приложения. nil — её не прикладывали.
func readPhoto(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, apiErr{http.StatusBadRequest, "Не получилось прочитать картинку."}
	}
	if len(data) > maxPhoto {
		return nil, apiErr{http.StatusRequestEntityTooLarge, "Картинка слишком большая: можно до " + sizeText(maxPhoto) + "."}
	}
	switch http.DetectContentType(data) {
	case "image/jpeg", "image/png", "image/webp":
		return data, nil
	}
	return nil, apiErr{http.StatusBadRequest, "Это не картинка. Подойдёт JPG или PNG."}
}

// uploadShot загружает картинку из приложения. Вызывать, когда ясно, что сообщение примут и оно учтено в лимите:
// каждая загрузка проходит через чат владельца.
func (b *Bot) uploadShot(m *said) (err error) {
	if m.data != nil {
		m.photo, err = b.uploadPhoto(m.data)
		m.data = nil
	}
	return err
}

// uploadPhoto сохраняет картинку в Telegram и возвращает file_id. Другого способа, кроме как отправить её
// в чат, нет: бот шлёт её владельцу без звука и сразу убирает, а настоящее сообщение придёт следом.
func (b *Bot) uploadPhoto(data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	failed := apiErr{http.StatusBadGateway, "Не получилось отправить картинку. Попробуй ещё раз или опиши словами."}
	if b.cfg.AdminID == 0 {
		return "", failed
	}
	p := tgbotapi.NewPhoto(b.cfg.AdminID, tgbotapi.FileBytes{Name: "screenshot.jpg", Bytes: data})
	p.DisableNotification = true
	sent, err := b.api.Send(p)
	if err != nil {
		log.Printf("поддержка: картинка не загрузилась: %v", err)
		return "", failed
	}
	if _, err := b.api.Request(tgbotapi.NewDeleteMessage(b.cfg.AdminID, sent.MessageID)); err != nil {
		log.Printf("поддержка: временная картинка осталась в чате: %v", err)
	}
	if len(sent.Photo) == 0 {
		return "", failed
	}
	return sent.Photo[len(sent.Photo)-1].FileID, nil
}

// rawFile — ответ не в JSON, а как есть.
type rawFile struct {
	ctype string
	data  []byte
}

// apiTicketPhoto отдаёт скриншот из переписки: автору обращения или владельцу.
func (b *Bot) apiTicketPhoto(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	i, err := strconv.Atoi(r.PathValue("i"))
	t, terr := b.ticket(id)
	if terr != nil || !owns(t, u.ID) && !b.isAdminID(u.ID) {
		return nil, errNoTicket
	}
	if err != nil || i < 0 || i >= len(t.Msgs) || t.Msgs[i].Photo == "" {
		return nil, apiErr{http.StatusNotFound, "Такой картинки нет."}
	}
	leave, err := b.heavy.enter(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	defer leave()
	data, err := b.loadPhoto(ctx, t.Msgs[i].Photo)
	if err != nil {
		log.Printf("поддержка: скриншот не скачался: %v", err)
		return nil, apiErr{http.StatusBadGateway, "Картинка сейчас не загружается."}
	}
	ctype := http.DetectContentType(data)
	if !strings.HasPrefix(ctype, "image/") {
		return nil, apiErr{http.StatusBadGateway, "Картинка сейчас не загружается."}
	}
	return rawFile{ctype, data}, nil
}

func (b *Bot) loadPhoto(ctx context.Context, fileID string) ([]byte, error) {
	f, err := b.api.GetFile(tgbotapi.FileConfig{FileID: fileID})
	if err != nil {
		return nil, err
	}
	base := b.fileBase
	if base == "" {
		base = tgbotapi.FileEndpoint
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	hide := func(err error) error { return errors.New(strings.ReplaceAll(err.Error(), b.api.Token, "…")) } // в адресе токен бота
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(base, b.api.Token, f.FilePath), nil)
	if err != nil {
		return nil, hide(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, hide(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxPhotoLoad))
}
