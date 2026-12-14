package bot

import (
	"path/filepath"
	"testing"

	"dedline-bot/internal/storage"
)

func TestPickSession(t *testing.T) {
	open := func(st storage.State) *storage.Store {
		s, _ := storage.Open(filepath.Join(t.TempDir(), "state.json"))
		s.Update(func(x *storage.State) { *x = st })
		return s
	}
	get := func(s *storage.Store) (v string, dead bool) {
		s.View(func(x *storage.State) { v, dead = x.MoodleSession, x.SessionDead })
		return
	}

	// Первый запуск: cookie только в .env.
	s := open(storage.State{})
	if v, from := pickSession(s, "MoodleSession=AAA"); v != "AAA" || from {
		t.Fatalf("первый запуск: %q %v", v, from)
	}

	// Потом пришла /cookie BBB, .env не трогали — остаётся BBB.
	s.Update(func(x *storage.State) { x.MoodleSession = "BBB" })
	if v, from := pickSession(s, "AAA"); v != "BBB" || from {
		t.Fatalf(".env не менялся — главная cookie из state.json: %q %v", v, from)
	}

	// В .env вписали новую CCC — после перезапуска берём её.
	s.Update(func(x *storage.State) { x.SessionDead = true })
	if v, from := pickSession(s, "CCC"); v != "CCC" || !from {
		t.Fatalf("новая cookie в .env должна победить: %q %v", v, from)
	}
	if v, dead := get(s); v != "CCC" || dead {
		t.Fatalf("в состоянии: %q dead=%v", v, dead)
	}
	// Следующий перезапуск с тем же .env ничего не меняет, даже если /cookie прислали новую.
	s.Update(func(x *storage.State) { x.MoodleSession = "DDD" })
	if v, _ := pickSession(s, "CCC"); v != "DDD" {
		t.Fatalf("повторный запуск: %q", v)
	}

	// Обновление бота: отпечатка ещё нет. Рабочую сохранённую cookie не трогаем…
	s = open(storage.State{MoodleSession: "OLD"})
	if v, _ := pickSession(s, "ENV"); v != "OLD" {
		t.Fatalf("рабочую cookie нельзя менять на старую из .env: %q", v)
	}
	// …а мёртвую — меняем на ту, что в .env (как было у владельца: новая cookie в .env, старая в state.json).
	s = open(storage.State{MoodleSession: "OLD", SessionDead: true})
	if v, from := pickSession(s, "NEW"); v != "NEW" || !from {
		t.Fatalf("мёртвую cookie надо заменить на новую из .env: %q %v", v, from)
	}
}
