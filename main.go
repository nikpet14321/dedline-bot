// Телеграм-бот дедлайнов РТУ МИРЭА: следит за СДО (online-edu.mirea.ru) и расписанием группы.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"dedline-bot/internal/bot"
	"dedline-bot/internal/config"
	"dedline-bot/internal/storage"
)

func main() {
	envFile := flag.String("env", ".env", "путь к файлу с настройками")
	flag.Parse()

	cfg, err := config.Load(*envFile)
	if err != nil {
		log.Fatalf("настройки: %v", err)
	}
	store, err := storage.Open(cfg.StateFile)
	if err != nil {
		log.Fatalf("состояние (%s): %v", cfg.StateFile, err)
	}
	b, err := bot.New(cfg, store)
	if err != nil {
		log.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	b.Run(ctx)
	log.Println("бот остановлен")
}
