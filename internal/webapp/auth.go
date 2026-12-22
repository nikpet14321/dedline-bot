// Package webapp — Telegram Mini App: проверка подписи Telegram и файлы интерфейса.
package webapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// User — кто открыл приложение (из подписанных Telegram данных запуска).
type User struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	UserName  string `json:"username"`
}

var (
	ErrBadInitData = errors.New("данные запуска не прошли проверку")
	ErrExpired     = errors.New("данные запуска устарели")
)

// Validate проверяет initData: подпись сделана Telegram с токеном этого бота и не старше maxAge.
// Без верной подписи нельзя выдать себя за другого пользователя.
// https://core.telegram.org/bots/webapps#validating-data-received-via-the-mini-app
func Validate(initData, token string, now time.Time, maxAge time.Duration) (User, error) {
	if initData == "" || token == "" {
		return User{}, ErrBadInitData
	}
	values, err := url.ParseQuery(initData)
	if err != nil {
		return User{}, ErrBadInitData
	}
	for _, v := range values {
		if len(v) != 1 { // повторяющихся полей Telegram не присылает
			return User{}, ErrBadInitData
		}
	}
	got, err := hex.DecodeString(values.Get("hash"))
	if err != nil || len(got) != sha256.Size {
		return User{}, ErrBadInitData
	}
	// Поле signature (подпись для сторонних сервисов) появилось позже hash. Документация не говорит
	// прямо, входит ли оно в строку проверки, поэтому принимаем оба варианта: оба требуют токена бота.
	if !hmac.Equal(got, sign(values, token, "hash")) && !hmac.Equal(got, sign(values, token, "hash", "signature")) {
		return User{}, ErrBadInitData
	}

	ts, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	if err != nil {
		return User{}, ErrBadInitData
	}
	age := now.Sub(time.Unix(ts, 0))
	if age > maxAge {
		return User{}, ErrExpired
	}
	if age < -5*time.Minute { // часы сервера могут немного отставать, но не больше
		return User{}, ErrBadInitData
	}
	var u User
	if err := json.Unmarshal([]byte(values.Get("user")), &u); err != nil || u.ID == 0 {
		return User{}, ErrBadInitData
	}
	return u, nil
}

func sign(values url.Values, token string, skip ...string) []byte {
	var lines []string
next:
	for k, v := range values {
		for _, s := range skip {
			if k == s {
				continue next
			}
		}
		lines = append(lines, k+"="+v[0])
	}
	sort.Strings(lines)
	secret := mac([]byte("WebAppData"), token)
	return mac(secret, strings.Join(lines, "\n"))
}

func mac(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}
