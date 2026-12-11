package domain

import "errors"

// Все ошибки пакета — здесь.
var (
	// ErrUnsupported — на этой системе не реализовано.
	ErrUnsupported = errors.New("vwebview: система не поддерживается")
	// ErrNoRuntime — в системе нет веб-движка (WebView2).
	ErrNoRuntime = errors.New("vwebview: веб-движок не установлен")
	// ErrAlreadyRunning — экземпляр с тем же ID уже запущен; ему переданы
	// аргументы этого запуска, а этот должен выйти.
	ErrAlreadyRunning = errors.New("vwebview: приложение уже запущено")
	// ErrAppExists — приложение в процессе может быть только одно.
	ErrAppExists = errors.New("vwebview: приложение уже создано")
	// ErrClosed — приложение или окно уже закрыто.
	ErrClosed = errors.New("vwebview: закрыто")
	// ErrNoView — движок не создал окно или не отдал страницу.
	ErrNoView = errors.New("vwebview: движок не создал окно")
	// ErrInvalid — неверные параметры (нет обязательного поля).
	ErrInvalid = errors.New("vwebview: неверные параметры")
)
