package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// У обращений, созданных с общим счётом, номера расставляются заново, отдельно для вопросов и идей.
func TestTicketNums(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	old := `{"ticket_seq":3,"tickets":[{"id":1,"kind":"support"},{"id":2,"kind":"idea"},{"id":3,"kind":"support"}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // повторное открытие ничего не меняет
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Update(func(s *State) {
			if a, b, c := s.Tickets[0].Num, s.Tickets[1].Num, s.Tickets[2].Num; a != 1 || b != 1 || c != 2 {
				t.Errorf("номера: %d %d %d", a, b, c)
			}
			if s.TicketNums["support"] != 2 || s.TicketNums["idea"] != 1 {
				t.Errorf("счёт: %v", s.TicketNums)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBrokenState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("первый запуск: %v", err)
	}
	if err := st.Update(func(s *State) { s.ManualSeq = 7 }); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Backup(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 3); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", " \n", `{"manual_seq":`} {
		os.WriteFile(path, []byte(data), 0o600)
		if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "state-2026-12-24.json") {
			t.Errorf("%q: %v", data, err)
		}
	}
}

func TestSaveOnlyChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, _ := Open(path)
	st.Update(func(s *State) { s.ManualSeq = 1 })
	os.Remove(path)
	st.Update(func(*State) {})
	if _, err := os.Stat(path); err == nil {
		t.Error("записал, хотя ничего не поменялось")
	}
	st.Update(func(s *State) { s.ManualSeq = 2 })
	if st, err := Open(path); err != nil || st.s.ManualSeq != 2 {
		t.Errorf("изменение не записалось: %v", err)
	}
}
